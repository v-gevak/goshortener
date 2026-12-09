package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/v-gevak/goshortener/internal/auth"
	"github.com/v-gevak/goshortener/internal/handler/mocks"
	"go.uber.org/mock/gomock"
)

type blockingDeletionService struct {
	URLService
	started chan deletionCall
	release chan struct{}
}

type deletionCall struct {
	ctx  context.Context
	data map[string][]string
}

func (s *blockingDeletionService) DeleteByKeys(ctx context.Context, data map[string][]string) error {
	select {
	case <-s.release:
		return nil
	case s.started <- deletionCall{ctx: ctx, data: data}:
		<-s.release
	}
	return nil
}

func TestDeleteByKeysAcceptsBeforeDeletionCompletes(t *testing.T) {
	svc := &blockingDeletionService{
		started: make(chan deletionCall, 1),
		release: make(chan struct{}),
	}
	h := New(svc, nil)
	defer close(svc.release)

	request := httptest.NewRequest(http.MethodDelete, "/api/user/urls", strings.NewReader(`["abc","",null,"def"]`))
	ctx, cancel := context.WithCancel(auth.WithUserID(request.Context(), "owner"))
	defer cancel()
	response := httptest.NewRecorder()
	responded := make(chan struct{})
	go func() {
		h.DeleteByKeys(response, request.WithContext(ctx))
		close(responded)
	}()

	select {
	case <-responded:
		if response.Code != http.StatusAccepted {
			t.Fatalf("status = %d, want %d", response.Code, http.StatusAccepted)
		}
	case <-time.After(time.Second):
		t.Fatal("handler waited for deletion to finish")
	}

	cancel()
	select {
	case call := <-svc.started:
		if len(call.data) != 1 || !slices.Equal(call.data["owner"], []string{"abc", "", "", "def"}) {
			t.Fatalf("unexpected deletion: %v", call.data)
		}
		if err := call.ctx.Err(); err != nil {
			t.Fatalf("request cancellation affected deletion: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("background deletion did not start")
	}
}

func TestDeleteByKeysRejectsInvalidBody(t *testing.T) {
	for _, tt := range []struct {
		name string
		body string
	}{
		{name: "empty body"},
		{name: "malformed JSON", body: `["abc"`},
		{name: "object", body: `{"key":"abc"}`},
		{name: "null body", body: `null`},
		{name: "number item", body: `[42]`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			h := New(mocks.NewMockURLService(ctrl), mocks.NewMockLogger(ctrl))
			ctx := auth.WithUserID(t.Context(), "owner")
			request := httptest.NewRequestWithContext(ctx, http.MethodDelete, "/api/user/urls", strings.NewReader(tt.body))
			response := httptest.NewRecorder()

			h.DeleteByKeys(response, request)

			if response.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d", response.Code, http.StatusBadRequest)
			}
		})
	}
}

func TestDeleteByKeysRejectsWhenQueueIsFull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &Handler{deleteChan: make(chan deleteJob, 1)}
		ctx := auth.WithUserID(t.Context(), "owner")

		for _, want := range []int{http.StatusAccepted, http.StatusServiceUnavailable} {
			request := httptest.NewRequestWithContext(ctx, http.MethodDelete, "/api/user/urls", strings.NewReader(`["abc"]`))
			response := httptest.NewRecorder()
			h.DeleteByKeys(response, request)
			if response.Code != want {
				t.Fatalf("status = %d, want %d", response.Code, want)
			}
		}
	})
}

func TestDeleteWorkerFlushesOnTick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc := mocks.NewMockURLService(ctrl)
		log := mocks.NewMockLogger(ctrl)
		keys := slices.Repeat([]string{"abc"}, 501)
		var flushed atomic.Bool
		svc.EXPECT().DeleteByKeys(gomock.Any(), map[string][]string{"owner": keys}).DoAndReturn(
			func(context.Context, map[string][]string) error {
				flushed.Store(true)
				return nil
			},
		)

		h := New(svc, log)
		defer h.Close()
		h.deleteChan <- deleteJob{UserID: "owner"}
		synctest.Wait()
		time.Sleep(deleteFlushPeriod)
		synctest.Wait()

		h.deleteChan <- deleteJob{UserID: "owner", ShortKeys: keys}
		synctest.Wait()
		if flushed.Load() {
			t.Fatal("batch was flushed before the tick")
		}
		time.Sleep(deleteFlushPeriod)
		synctest.Wait()
		if !flushed.Load() {
			t.Fatal("batch was not flushed on the tick")
		}
		time.Sleep(deleteFlushPeriod)
		synctest.Wait()
	})
}

func TestHandlerCloseFlushesAndRejectsNewDeletes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc := mocks.NewMockURLService(ctrl)
		svc.EXPECT().DeleteByKeys(gomock.Any(), map[string][]string{"owner": {"abc"}}).Return(nil)

		h := New(svc, mocks.NewMockLogger(ctrl))
		h.deleteChan <- deleteJob{UserID: "owner", ShortKeys: []string{"abc"}}
		h.Close()
		h.Close()

		ctx := auth.WithUserID(t.Context(), "owner")
		request := httptest.NewRequestWithContext(ctx, http.MethodDelete, "/api/user/urls", strings.NewReader(`["def"]`))
		response := httptest.NewRecorder()
		h.DeleteByKeys(response, request)
		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want %d", response.Code, http.StatusServiceUnavailable)
		}
	})
}
