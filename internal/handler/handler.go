package handler

import (
	"context"
	"sync"

	"github.com/v-gevak/goshortener/internal/logger"
	"github.com/v-gevak/goshortener/internal/service"
)

//go:generate go run go.uber.org/mock/mockgen -source=handler.go -destination=mocks/handler_mock.go -package=mocks -typed
type URLService interface {
	Shorten(ctx context.Context, originalURL, userID string) (string, error)
	ShortenBatch(ctx context.Context, originalURLs []string, userID string) ([]string, error)
	Expand(ctx context.Context, key string) (string, error)
	ExpandBatchByUser(ctx context.Context, userID string) ([]service.UserURL, error)
	DeleteByKeys(ctx context.Context, data map[string][]string) error
	Ping(ctx context.Context) error
}

type Logger interface {
	Error(msg string, fields ...logger.Field)
	Info(msg string, fields ...logger.Field)
}

type Handler struct {
	service    URLService
	log        Logger
	deleteMu   sync.Mutex
	deleteChan chan deleteJob // nil after Close stops accepting jobs
	deleteDone chan struct{}
}

func New(s URLService, log Logger) *Handler {
	h := &Handler{
		service:    s,
		log:        log,
		deleteChan: make(chan deleteJob, deleteQueueSize),
		deleteDone: make(chan struct{}),
	}

	go h.deleteWorker(h.deleteChan)

	return h
}

func (h *Handler) Close() {
	h.deleteMu.Lock()
	if h.deleteChan != nil {
		close(h.deleteChan)
		h.deleteChan = nil
	}
	h.deleteMu.Unlock()

	<-h.deleteDone
}
