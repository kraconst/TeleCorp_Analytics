package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type accountSyncFunc func(context.Context, int64, int64) (usecase.SyncResult, error)

func (f accountSyncFunc) SyncAccount(ctx context.Context, companyID, accountID int64) (usecase.SyncResult, error) {
	return f(ctx, companyID, accountID)
}

func TestSyncAccountEndpointScopeAndErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, path string
		result     usecase.SyncResult
		err        error
		want       int
		body       string
		calls      bool
	}{
		{"invalid account", "/accounts/0/sync?company_id=3", usecase.SyncResult{}, nil, http.StatusBadRequest, "invalid account id", false},
		{"invalid company", "/accounts/9/sync?company_id=0", usecase.SyncResult{}, nil, http.StatusBadRequest, "invalid company_id", false},
		{"success", "/accounts/9/sync?company_id=3", usecase.SyncResult{ChatsProcessed: 2, NewMessages: 7}, nil, http.StatusOK, `"new_messages":7`, true},
		{"missing", "/accounts/9/sync?company_id=3", usecase.SyncResult{}, domain.ErrNotFound, http.StatusNotFound, "account not found", true},
		{"busy", "/accounts/9/sync?company_id=3", usecase.SyncResult{}, domain.ErrConflict, http.StatusConflict, "already syncing", true},
		{"unconfigured", "/accounts/9/sync?company_id=3", usecase.SyncResult{}, usecase.ErrTelegramUnavailable, http.StatusServiceUnavailable, "not configured", true},
		{"revoked", "/accounts/9/sync?company_id=3", usecase.SyncResult{}, usecase.ErrTelegramSessionInvalid, http.StatusConflict, "reconnect", true},
		{"timeout", "/accounts/9/sync?company_id=3", usecase.SyncResult{}, context.DeadlineExceeded, http.StatusGatewayTimeout, "timed out", true},
		{"partial", "/accounts/9/sync?company_id=3", usecase.SyncResult{ChatsProcessed: 1, NewMessages: 2}, errors.New("private details"), http.StatusInternalServerError, `"new_messages":2`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			h.SetAccountSync(accountSyncFunc(func(ctx context.Context, companyID, accountID int64) (usecase.SyncResult, error) {
				calls++
				if _, ok := ctx.Deadline(); !ok || companyID != 3 || accountID != 9 {
					t.Fatalf("wrong deadline or scope: %d %d", companyID, accountID)
				}
				return tc.result, tc.err
			}))
			response := httptest.NewRecorder()
			h.InitRoutes().ServeHTTP(response, httptest.NewRequest(http.MethodPost, tc.path, nil))
			if (calls == 1) != tc.calls || response.Code != tc.want || !strings.Contains(response.Body.String(), tc.body) || strings.Contains(response.Body.String(), "private details") {
				t.Fatalf("calls=%d status=%d body=%s", calls, response.Code, response.Body)
			}
		})
	}
}

func TestSyncAccountEndpointReturns503WithoutConfiguredService(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	response := httptest.NewRecorder()
	h.InitRoutes().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/accounts/1/sync", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
}

func TestSyncAccountDeliversTimeoutAfterServerWriteDeadline(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const ordinaryWriteTimeout = 100 * time.Millisecond
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetAccountSync(accountSyncFunc(func(ctx context.Context, companyID, accountID int64) (usecase.SyncResult, error) {
		timer := time.NewTimer(2 * ordinaryWriteTimeout)
		defer timer.Stop()
		select {
		case <-timer.C:
			return usecase.SyncResult{ChatsProcessed: 1, NewMessages: 2}, context.DeadlineExceeded
		case <-ctx.Done():
			return usecase.SyncResult{}, ctx.Err()
		}
	}))

	server := httptest.NewUnstartedServer(h.InitRoutes())
	server.Config.WriteTimeout = ordinaryWriteTimeout
	server.Start()
	defer server.Close()
	client := server.Client()
	client.Timeout = 5 * time.Second
	response, err := client.Post(server.URL+"/accounts/9/sync?company_id=3", "", nil)
	if err != nil {
		t.Fatalf("receive sync response: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("expected 504, got %d", response.StatusCode)
	}
	var payload struct {
		Result usecase.SyncResult `json:"result"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if payload.Result.ChatsProcessed != 1 || payload.Result.NewMessages != 2 {
		t.Fatalf("expected partial sync result, got %+v", payload.Result)
	}
}

func TestSyncAccountEndpointPartialConflictReturns409WithResult(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetAccountSync(accountSyncFunc(func(ctx context.Context, companyID, accountID int64) (usecase.SyncResult, error) {
		return usecase.SyncResult{ChatsProcessed: 1, NewMessages: 2}, domain.ErrConflict
	}))

	response := httptest.NewRecorder()
	h.InitRoutes().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/accounts/9/sync?company_id=3", nil))
	if response.Code != http.StatusConflict {
		t.Fatalf("expected status 409, got %d body=%s", response.Code, response.Body)
	}

	var payload struct {
		Error  string              `json:"error"`
		Result *usecase.SyncResult `json:"result"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal response: %v body=%s", err, response.Body)
	}
	if payload.Error == "" {
		t.Fatalf("expected non-empty error field, body=%s", response.Body)
	}
	if payload.Result == nil || payload.Result.ChatsProcessed != 1 || payload.Result.NewMessages != 2 {
		t.Fatalf("unexpected result=%+v body=%s", payload.Result, response.Body)
	}
}

func TestSyncAccountEndpointTimeoutWithPartialResultAndClientCancel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("partial progress before timeout returns 504 with result", func(t *testing.T) {
		h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		h.SetAccountSync(accountSyncFunc(func(ctx context.Context, companyID, accountID int64) (usecase.SyncResult, error) {
			return usecase.SyncResult{ChatsProcessed: 2, NewMessages: 5}, context.DeadlineExceeded
		}))

		response := httptest.NewRecorder()
		h.InitRoutes().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/accounts/9/sync?company_id=3", nil))
		if response.Code != http.StatusGatewayTimeout {
			t.Fatalf("expected status 504, got %d body=%s", response.Code, response.Body)
		}

		var payload struct {
			Error  string              `json:"error"`
			Result *usecase.SyncResult `json:"result"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
			t.Fatalf("unmarshal response: %v body=%s", err, response.Body)
		}
		if payload.Result == nil || payload.Result.ChatsProcessed != 2 || payload.Result.NewMessages != 5 {
			t.Fatalf("unexpected result=%+v body=%s", payload.Result, response.Body)
		}
	})

	t.Run("client cancellation does not map to 504", func(t *testing.T) {
		h := New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		h.SetAccountSync(accountSyncFunc(func(ctx context.Context, companyID, accountID int64) (usecase.SyncResult, error) {
			return usecase.SyncResult{}, context.DeadlineExceeded
		}))

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		req := httptest.NewRequest(http.MethodPost, "/accounts/9/sync?company_id=3", nil).WithContext(ctx)
		response := httptest.NewRecorder()
		h.InitRoutes().ServeHTTP(response, req)
		if response.Code == http.StatusGatewayTimeout {
			t.Fatalf("client-canceled request must not return 504, body=%s", response.Body)
		}
	})
}
