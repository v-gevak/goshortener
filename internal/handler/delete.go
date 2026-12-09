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

	var shortKeys dto.DeleteURLsByKeysRequest
	if err := json.Unmarshal(body, &shortKeys); err != nil || shortKeys == nil {
		h.writeError(w, apperrors.NewValidationError("", "expected a JSON array of strings"))
		return
	}

	if h.enqueueDelete(deleteJob{UserID: userID, ShortKeys: shortKeys}) {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
}

func (h *Handler) enqueueDelete(job deleteJob) bool {
	h.deleteMu.Lock()
	defer h.deleteMu.Unlock()

	select {
	case h.deleteChan <- job:
		return true
	default:
		return false
	}
}

func (h *Handler) deleteURLs(data map[string][]string) {
	ctx, cancel := context.WithTimeout(context.Background(), urlDeletionTimeout)
	defer cancel()
	if err := h.service.DeleteByKeys(ctx, data); err != nil {
		h.log.Error("URL deletion failed", logger.Error(err))
	}
}

func (h *Handler) deleteWorker(jobs <-chan deleteJob) {
	defer close(h.deleteDone)
	ticker := time.NewTicker(deleteFlushPeriod)
	defer ticker.Stop()
	data := make(map[string][]string)

	defer func() {
		if value := recover(); value != nil {
			h.log.Error("URL deletion panicked", logger.String("panic", fmt.Sprint(value)))
		}
	}()

	for {
		select {
		case job, ok := <-jobs:
			if !ok {
				if len(data) > 0 {
					h.deleteURLs(data)
				}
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
