package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/v-gevak/goshortener/internal/apperrors"
	"github.com/v-gevak/goshortener/internal/dto"
	"github.com/v-gevak/goshortener/internal/logger"
)

const (
	urlDeletionTimeout = 10 * time.Second
	deleteFlushPeriod  = 5 * time.Second
	deleteQueueSize    = 128
)

type deleteJob struct {
	UserID    string
	ShortKeys []string
}

func (h *Handler) DeleteByKeys(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}

	body, err := readRequestBody(w, r)
	if err != nil {
		h.writeError(w, err)
		return
	}

	var ShortKeys dto.DeleteURLsByKeysRequest
	if err := json.Unmarshal(body, &ShortKeys); err != nil || ShortKeys == nil {
		h.writeError(w, apperrors.NewValidationError("", "expected a JSON array of strings"))
		return
	}

	select {
	case h.deleteChan <- deleteJob{UserID: userID, ShortKeys: ShortKeys}:
		w.WriteHeader(http.StatusAccepted)
	default:
		http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
	}
}

func (h *Handler) deleteURLs(data map[string][]string) {
	ctx, cancel := context.WithTimeout(context.Background(), urlDeletionTimeout)
	defer cancel()
	if err := h.service.DeleteByKeys(ctx, data); err != nil {
		h.log.Error("URL deletion failed", logger.Error(err))
	}
}

func (h *Handler) deleteWorker() {
	ticker := time.NewTicker(deleteFlushPeriod)
	data := make(map[string][]string)

	defer func() {
		if value := recover(); value != nil {
			h.log.Error("URL deletion panicked", logger.String("panic", fmt.Sprint(value)))
		}

		ticker.Stop()
	}()

	for {
		select {
		case job, ok := <-h.deleteChan:
			if !ok {
				return
			}
			if len(job.ShortKeys) > 0 {
				data[job.UserID] = append(data[job.UserID], job.ShortKeys...)
			}
		case <-ticker.C:
			if len(data) > 0 {
				h.deleteURLs(data)
				data = make(map[string][]string)
			}
		}
	}
}
