package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/v-gevak/goshortener/internal/apperrors"
	"github.com/v-gevak/goshortener/internal/base62"
	"github.com/v-gevak/goshortener/internal/entity"
	"github.com/v-gevak/goshortener/migrations"
)

const (
	findByOriginal = `SELECT short_key, original_url, COALESCE(user_id, '') AS user_id FROM links WHERE original_url = $1`
)

type dbStorage struct {
	db *sql.DB
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func newDBStorage(ctx context.Context, dsn string) (*dbStorage, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("cannot open database connection: %w", err)
	}

	err = migrations.ApplyAll(ctx, db)

	if err != nil {
		db.Close()
		return nil, fmt.Errorf("cannot initialize database: %w", err)
	}

	return &dbStorage{db: db}, nil
}

func (s *dbStorage) Get(ctx context.Context, key string) (*entity.URL, error) {
	row := s.db.QueryRowContext(ctx, `SELECT short_key, original_url, COALESCE(user_id, '') AS user_id,
		deleted_at IS NOT NULL AS deleted FROM links WHERE short_key = $1`, key)

	e := new(entity.URL)
	var deleted bool

	err := row.Scan(&e.Key, &e.Original, &e.UserID, &deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperrors.ErrNotFound
	}

	if err != nil {
		return nil, fmt.Errorf("cannot find URL by short key: %w", err)
	}
	if deleted {
		return nil, apperrors.ErrDeleted
	}

	return e, nil
}

func (s *dbStorage) GetBatchByUser(ctx context.Context, userID string) ([]*entity.URL, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT short_key, original_url, COALESCE(user_id, '') AS user_id FROM links WHERE user_id = $1 AND deleted_at IS NULL`, userID)
	if err != nil {
		return nil, fmt.Errorf("cannot find URLs by user_id: %w", err)
	}
	defer rows.Close()

	var entities []*entity.URL

	for rows.Next() {
		e := new(entity.URL)
		err = rows.Scan(&e.Key, &e.Original, &e.UserID)

		if err != nil {
			return nil, fmt.Errorf("cannot find URLs by user_id: %w", err)
		}
		entities = append(entities, e)
	}

	err = rows.Err()
	if err != nil && err != sql.ErrNoRows {
		return nil, fmt.Errorf("cannot find URLs by user_id: %w", err)
	}

	return entities, nil
}

func (s *dbStorage) SetIfAbsent(ctx context.Context, originalURL, userID string) (*entity.URL, error) {
	return getOrCreateURL(ctx, s.db, originalURL, userID)
}

func (s *dbStorage) SetBatchIfAbsent(ctx context.Context, originalURLs []string, userID string) ([]*entity.URL, error) {
	orderedURLs := slices.Clone(originalURLs)
	slices.Sort(orderedURLs)
	orderedURLs = slices.Compact(orderedURLs)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("cannot begin batch transaction: %w", err)
	}

	defer tx.Rollback()

	byURL := make(map[string]*entity.URL, len(orderedURLs))
	for _, originalURL := range orderedURLs {
		stored, err := getOrCreateURL(ctx, tx, originalURL, userID)
		if err != nil && !errors.Is(err, apperrors.ErrConflict) {
			return nil, err
		}

		byURL[originalURL] = stored
	}

	result := make([]*entity.URL, len(originalURLs))
	for i, originalURL := range originalURLs {
		result[i] = byURL[originalURL]
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("cannot commit batch transaction: %w", err)
	}

	return result, nil
}

func (s *dbStorage) DeleteByKeys(ctx context.Context, data map[string][]string) error {
	var userIDs, keys []string
	for userID, shortKeys := range data {
		for _, shortKey := range shortKeys {
			userIDs = append(userIDs, userID)
			keys = append(keys, shortKey)
		}
	}
	if len(keys) == 0 {
		return nil
	}

	_, err := s.db.ExecContext(ctx, `
		UPDATE links AS l
		SET deleted_at = now()
		FROM unnest($1::text[], $2::text[]) AS batch(user_id, short_key)
		WHERE l.user_id = batch.user_id
		  AND l.short_key = batch.short_key
		  AND l.deleted_at IS NULL`, userIDs, keys)
	if err != nil {
		return fmt.Errorf("cannot execute delete by keys: %w", err)
	}

	return nil
}

func (s *dbStorage) Ping(ctx context.Context) error {
	if err := s.db.PingContext(ctx); err != nil {
		return fmt.Errorf("cannot ping database: %w", err)
	}
	return nil
}

func (s *dbStorage) Close() error {
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("cannot close database: %w", err)
	}
	return nil
}

func getOrCreateURL(ctx context.Context, conn queryRower, originalURL, userID string) (*entity.URL, error) {
	var nextID int64
	err := conn.QueryRowContext(ctx, `SELECT nextval(pg_get_serial_sequence('links', 'id'))`).Scan(&nextID)
	if err != nil {
		return nil, fmt.Errorf("cannot get next URL ID: %w", err)
	}

	e := &entity.URL{UserID: userID}
	shortKey := base62.EncodeID(nextID)

	err = conn.QueryRowContext(
		ctx,
		`INSERT INTO links (id, short_key, original_url, user_id)
				VALUES ($1, $2, $3, NULLIF($4, ''))
				ON CONFLICT (original_url) DO NOTHING
				RETURNING short_key, original_url
		`,
		nextID, shortKey, originalURL, userID,
	).Scan(&e.Key, &e.Original)

	if err == nil {
		return e, nil
	}

	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("cannot insert URL: %w", err)
	}

	if err := conn.QueryRowContext(ctx, findByOriginal, originalURL).Scan(&e.Key, &e.Original, &e.UserID); err != nil {
		return nil, fmt.Errorf("cannot find existing URL after conflict: %w", err)
	}

	return e, apperrors.ErrConflict
}
