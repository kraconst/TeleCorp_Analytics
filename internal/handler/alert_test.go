package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/handler"
	"github.com/kraconst/GO_server/internal/usecase"
)

func alertTestRouter(u *usecase.AlertUsecase) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := handler.New(nil, nil, nil, nil, nil, nil, u, nil, nil, nil)
	r := gin.New()
	r.GET("/alerts", h.ListAlerts)
	r.POST("/alerts/:id/resolve", h.ResolveAlert)
	return r
}

func alertRequest(r http.Handler, method, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w
}

func TestAlertDemoResolutionChangesActiveFeed(t *testing.T) {
	r := alertTestRouter(nil)
	before := alertRequest(r, http.MethodGet, "/alerts")
	var alerts []domain.Alert
	if err := json.Unmarshal(before.Body.Bytes(), &alerts); err != nil || before.Code != http.StatusOK || len(alerts) != 2 {
		t.Fatalf("unexpected initial feed: %d %s (%v)", before.Code, before.Body, err)
	}
	for _, alert := range alerts {
		path := fmt.Sprintf("/alerts/%d/resolve", alert.ID)
		for range 2 {
			w := alertRequest(r, http.MethodPost, path)
			if w.Code != http.StatusOK || w.Body.String() != `{"status":"resolved"}` {
				t.Fatalf("resolve must be idempotent: %d %s", w.Code, w.Body)
			}
		}
	}
	after := alertRequest(r, http.MethodGet, "/alerts")
	if after.Code != http.StatusOK || after.Body.String() != "[]" {
		t.Fatalf("resolved alerts remain in feed: %d %s", after.Code, after.Body)
	}
	// A separate handler must start with its own demonstration data.
	fresh := alertRequest(alertTestRouter(nil), http.MethodGet, "/alerts")
	if err := json.Unmarshal(fresh.Body.Bytes(), &alerts); err != nil || len(alerts) != 2 {
		t.Fatalf("demo state leaked between handlers: %s", fresh.Body)
	}
}

func TestAlertResolveRejectsInvalidAndMissingIDs(t *testing.T) {
	r := alertTestRouter(nil)
	for _, id := range []string{"0", "-1", "abc", "1.5", "9223372036854775808"} {
		w := alertRequest(r, http.MethodPost, "/alerts/"+id+"/resolve")
		if w.Code != http.StatusBadRequest {
			t.Errorf("ID %q: expected 400, got %d", id, w.Code)
		}
	}
	if w := alertRequest(r, http.MethodPost, "/alerts/999/resolve"); w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing alert, got %d %s", w.Code, w.Body)
	}
}

type alertHandlerRepoStub struct {
	list          func(context.Context, int64) ([]domain.Alert, error)
	listByCompany func(context.Context, int64, domain.AlertFilter) ([]domain.Alert, error)
	resolve       func(context.Context, int64, int64) error
}

func (s alertHandlerRepoStub) Create(context.Context, domain.Alert) (int64, error) {
	return 0, errors.New("not used by HTTP API")
}

func (s alertHandlerRepoStub) ExistsActive(context.Context, int64, int64, domain.AlertType) (bool, error) {
	return false, nil
}

func (s alertHandlerRepoStub) FindExpiredNoReplyChats(context.Context) ([]domain.NoReplyChat, error) {
	return nil, nil
}

func (s alertHandlerRepoStub) CreateExpiredNoReply(context.Context, int64, int64, time.Time) (int64, error) {
	return 0, errors.New("not used by HTTP API")
}

func (s alertHandlerRepoStub) CloseClientReplyWait(context.Context, int64, int64, int64) error {
	return errors.New("not used by HTTP API")
}

func (s alertHandlerRepoStub) ListActiveByCompany(ctx context.Context, companyID int64) ([]domain.Alert, error) {
	return s.list(ctx, companyID)
}

func (s alertHandlerRepoStub) ListByCompany(ctx context.Context, companyID int64, filter domain.AlertFilter) ([]domain.Alert, error) {
	if s.listByCompany != nil {
		return s.listByCompany(ctx, companyID, filter)
	}
	return s.list(ctx, companyID)
}

func (s alertHandlerRepoStub) Resolve(ctx context.Context, companyID, id int64) error {
	return s.resolve(ctx, companyID, id)
}

func TestAlertHTTPUsesCompanyScopeAndMapsErrors(t *testing.T) {
	storageErr := errors.New("private database connection details")
	u := usecase.NewAlertUsecase(alertHandlerRepoStub{
		list: func(_ context.Context, companyID int64) ([]domain.Alert, error) {
			if companyID != 1 {
				t.Fatalf("unexpected company: %d", companyID)
			}
			return nil, storageErr
		},
		resolve: func(_ context.Context, companyID, id int64) error {
			if companyID != 1 {
				t.Fatalf("unexpected company: %d", companyID)
			}
			switch id {
			case 1:
				return nil
			case 2:
				return fmt.Errorf("lookup: %w", domain.ErrNotFound)
			default:
				return storageErr
			}
		},
	}, nil, nil)
	r := alertTestRouter(u)
	for _, tc := range []struct {
		method string
		path   string
		status int
	}{
		{http.MethodGet, "/alerts", http.StatusInternalServerError},
		{http.MethodPost, "/alerts/1/resolve", http.StatusOK},
		{http.MethodPost, "/alerts/2/resolve", http.StatusNotFound},
		{http.MethodPost, "/alerts/3/resolve", http.StatusInternalServerError},
	} {
		w := alertRequest(r, tc.method, tc.path)
		if w.Code != tc.status || strings.Contains(w.Body.String(), storageErr.Error()) {
			t.Errorf("%s %s: unexpected response %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
}

func TestAlertHTTPReturnsRepositoryDataAndEmptyArray(t *testing.T) {
	for _, alerts := range [][]domain.Alert{nil, {{ID: 42, CompanyID: 1, ChatID: 7, Type: domain.AlertTypeUrgent}}} {
		u := usecase.NewAlertUsecase(alertHandlerRepoStub{list: func(context.Context, int64) ([]domain.Alert, error) {
			return alerts, nil
		}}, nil, nil)
		w := alertRequest(alertTestRouter(u), http.MethodGet, "/alerts")
		var got []domain.Alert
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK || got == nil || len(got) != len(alerts) {
			t.Fatalf("unexpected feed: %d %s (%v)", w.Code, w.Body, err)
		}
		if len(got) > 0 && (got[0].ID != 42 || got[0].Type != domain.AlertTypeUrgent) {
			t.Fatalf("repository data was changed: %+v", got)
		}
	}
}

func TestAlertDemoSupportsConcurrentReadsAndResolution(t *testing.T) {
	r := alertTestRouter(nil)
	var workers sync.WaitGroup
	for i := range 32 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			if i%2 == 0 {
				if w := alertRequest(r, http.MethodGet, "/alerts"); w.Code != http.StatusOK {
					t.Errorf("list returned %d", w.Code)
				}
			} else if w := alertRequest(r, http.MethodPost, "/alerts/1/resolve"); w.Code != http.StatusOK {
				t.Errorf("resolve returned %d", w.Code)
			}
		}()
	}
	workers.Wait()
}

func TestAlertHTTPFilterPropagationAndValidation(t *testing.T) {
	t.Run("valid resolved and type filters reach repository", func(t *testing.T) {
		complaint := domain.AlertTypeComplaint
		urgent := domain.AlertTypeUrgent
		cases := []struct {
			name         string
			path         string
			wantCompany  int64
			wantResolved domain.AlertResolvedFilter
			wantType     *domain.AlertType
		}{
			{
				name:         "default omits query params",
				path:         "/alerts",
				wantCompany:  1,
				wantResolved: domain.AlertResolvedFalse,
			},
			{
				name:         "explicit resolved=false",
				path:         "/alerts?resolved=false",
				wantCompany:  1,
				wantResolved: domain.AlertResolvedFalse,
			},
			{
				name:         "resolved=true",
				path:         "/alerts?resolved=true",
				wantCompany:  1,
				wantResolved: domain.AlertResolvedTrue,
			},
			{
				name:         "resolved=all with type=complaint and company_id",
				path:         "/alerts?company_id=4&resolved=all&type=complaint",
				wantCompany:  4,
				wantResolved: domain.AlertResolvedAll,
				wantType:     &complaint,
			},
			{
				name:         "type=urgent with default resolved",
				path:         "/alerts?type=urgent",
				wantCompany:  1,
				wantResolved: domain.AlertResolvedFalse,
				wantType:     &urgent,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var gotCompany int64
				var gotFilter domain.AlertFilter
				u := usecase.NewAlertUsecase(alertHandlerRepoStub{
					listByCompany: func(_ context.Context, companyID int64, filter domain.AlertFilter) ([]domain.Alert, error) {
						gotCompany = companyID
						gotFilter = filter
						return nil, nil
					},
				}, nil, nil)

				w := alertRequest(alertTestRouter(u), http.MethodGet, tc.path)
				if w.Code != http.StatusOK {
					t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
				}
				if w.Body.String() != "[]" {
					t.Fatalf("expected '[]', got %q", w.Body.String())
				}
				if gotCompany != tc.wantCompany {
					t.Errorf("companyID = %d, want %d", gotCompany, tc.wantCompany)
				}
				if gotFilter.Resolved != tc.wantResolved {
					t.Errorf("resolved = %q, want %q", gotFilter.Resolved, tc.wantResolved)
				}
				if tc.wantType == nil && gotFilter.Type != nil {
					t.Errorf("expected nil type, got %q", *gotFilter.Type)
				}
				if tc.wantType != nil && (gotFilter.Type == nil || *gotFilter.Type != *tc.wantType) {
					t.Errorf("type = %v, want %q", gotFilter.Type, *tc.wantType)
				}
			})
		}
	})

	t.Run("invalid resolved or type rejected with 400 before repository", func(t *testing.T) {
		called := false
		u := usecase.NewAlertUsecase(alertHandlerRepoStub{
			listByCompany: func(context.Context, int64, domain.AlertFilter) ([]domain.Alert, error) {
				called = true
				return []domain.Alert{}, nil
			},
		}, nil, nil)
		r := alertTestRouter(u)

		badQueries := []string{
			"resolved=1",
			"resolved=0",
			"resolved=yes",
			"resolved=TRUE",
			"resolved=archived",
			"resolved=" + url.QueryEscape(" true"),
			"type=unknown",
			"type=NO_REPLY",
			"type=" + url.QueryEscape(" complaint"),
		}
		for _, q := range badQueries {
			called = false
			w := alertRequest(r, http.MethodGet, "/alerts?"+q)
			if w.Code != http.StatusBadRequest {
				t.Errorf("query %q: expected 400, got %d: %s", q, w.Code, w.Body.String())
			}
			if called {
				t.Errorf("query %q: expected repository not to be called", q)
			}
		}
	})
}

func TestAlertDemoArchiveAndTypeFiltering(t *testing.T) {
	r := alertTestRouter(nil)

	// Resolve alert 1 (no_reply), leaving alert 2 (complaint) active.
	if w := alertRequest(r, http.MethodPost, "/alerts/1/resolve"); w.Code != http.StatusOK {
		t.Fatalf("failed to resolve alert 1: %d %s", w.Code, w.Body.String())
	}

	decode := func(t *testing.T, path string) []domain.Alert {
		t.Helper()
		w := alertRequest(r, http.MethodGet, path)
		if w.Code != http.StatusOK {
			t.Fatalf("%s returned %d: %s", path, w.Code, w.Body.String())
		}
		var out []domain.Alert
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		return out
	}

	active := decode(t, "/alerts?resolved=false")
	if len(active) != 1 || active[0].ID != 2 || active[0].ResolvedAt != nil {
		t.Fatalf("unexpected active alerts: %+v", active)
	}

	resolved := decode(t, "/alerts?resolved=true")
	if len(resolved) != 1 || resolved[0].ID != 1 || resolved[0].ResolvedAt == nil {
		t.Fatalf("unexpected resolved alerts: %+v", resolved)
	}

	all := decode(t, "/alerts?resolved=all")
	if len(all) != 2 || all[0].ID != 2 || all[1].ID != 1 {
		t.Fatalf("unexpected all alerts: %+v", all)
	}

	byType := decode(t, "/alerts?resolved=all&type=complaint")
	if len(byType) != 1 || byType[0].ID != 2 {
		t.Fatalf("unexpected complaint alerts: %+v", byType)
	}

	wEmpty := alertRequest(r, http.MethodGet, "/alerts?resolved=true&type=complaint")
	if wEmpty.Code != http.StatusOK || wEmpty.Body.String() != "[]" {
		t.Fatalf("expected [] for resolved complaints, got %d %s", wEmpty.Code, wEmpty.Body.String())
	}
}
