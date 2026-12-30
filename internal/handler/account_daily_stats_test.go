package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/handler"
	"github.com/kraconst/GO_server/internal/usecase"
)

type mockDailyStatsRepoForHandler struct {
	getByAccountAndDateRangeFunc func(ctx context.Context, companyID, accountID int64, from, to time.Time) ([]domain.AccountDailyStats, error)
	getDashboardFunc             func(ctx context.Context, companyID int64, from, to time.Time) (*domain.DashboardStats, error)
	getAccountRatingsFunc        func(ctx context.Context, companyID int64, from, to time.Time) ([]domain.AccountRating, error)
}

func (m *mockDailyStatsRepoForHandler) Upsert(ctx context.Context, stats domain.AccountDailyStats) error {
	return nil
}
func (m *mockDailyStatsRepoForHandler) IncrementCounters(ctx context.Context, accountID int64, day time.Time, in, out, contacts int) error {
	return nil
}
func (m *mockDailyStatsRepoForHandler) GetByAccountAndDateRange(ctx context.Context, companyID, accountID int64, from, to time.Time) ([]domain.AccountDailyStats, error) {
	if m.getByAccountAndDateRangeFunc != nil {
		return m.getByAccountAndDateRangeFunc(ctx, companyID, accountID, from, to)
	}
	return nil, nil
}
func (m *mockDailyStatsRepoForHandler) GetByCompanyAndDateRange(ctx context.Context, companyID int64, from, to time.Time) ([]domain.AccountDailyStats, error) {
	return nil, nil
}
func (m *mockDailyStatsRepoForHandler) GetDashboard(ctx context.Context, companyID int64, from, to time.Time) (*domain.DashboardStats, error) {
	if m.getDashboardFunc != nil {
		return m.getDashboardFunc(ctx, companyID, from, to)
	}
	return &domain.DashboardStats{}, nil
}
func (m *mockDailyStatsRepoForHandler) GetAccountRatings(ctx context.Context, companyID int64, from, to time.Time) ([]domain.AccountRating, error) {
	if m.getAccountRatingsFunc != nil {
		return m.getAccountRatingsFunc(ctx, companyID, from, to)
	}
	return nil, nil
}

func setupStatsTestRouter(statsUc *usecase.AccountDailyStatsUsecase) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := handler.New(nil, nil, nil, nil, nil, statsUc, nil, nil, nil, nil)

	r.GET("/analytics/dashboard", h.GetDashboard)
	r.GET("/analytics/accounts", h.GetAccountRatings)
	return r
}

func TestHandler_GetDashboard_MockFallback(t *testing.T) {
	r := setupStatsTestRouter(nil)

	req, _ := http.NewRequest(http.MethodGet, "/analytics/dashboard", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", w.Code)
	}

	var resp domain.DashboardStats
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resp.MessagesIn == 0 {
		t.Errorf("expected non-zero messages_in in mock data")
	}
}

func TestHandler_GetDashboard_WithUsecase(t *testing.T) {
	repo := &mockDailyStatsRepoForHandler{
		getDashboardFunc: func(ctx context.Context, companyID int64, from, to time.Time) (*domain.DashboardStats, error) {
			return &domain.DashboardStats{
				MessagesIn:      999,
				MessagesOut:     888,
				ActiveChats:     50,
				NewContacts:     12,
				AvgResponseTime: 5 * time.Minute,
			}, nil
		},
	}
	uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
	r := setupStatsTestRouter(uc)

	req, _ := http.NewRequest(http.MethodGet, "/analytics/dashboard?from=2026-01-01&to=2026-01-10", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", w.Code)
	}

	var resp domain.DashboardStats
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resp.MessagesIn != 999 {
		t.Errorf("expected MessagesIn 999, got %d", resp.MessagesIn)
	}
}

func TestHandler_AnalyticsInclusiveRange(t *testing.T) {
	gin.SetMode(gin.TestMode)
	accounts := rbacAccountRepo{accounts: []domain.Account{
		{ID: 1, CompanyID: 1, EmployeeID: 1, Status: domain.StatusActive},
	}}
	var first, last time.Time
	repo := &mockDailyStatsRepoForHandler{
		getDashboardFunc: func(_ context.Context, _ int64, from, to time.Time) (*domain.DashboardStats, error) {
			first, last = from, to
			return &domain.DashboardStats{}, nil
		},
		getAccountRatingsFunc: func(_ context.Context, _ int64, from, to time.Time) ([]domain.AccountRating, error) {
			first, last = from, to
			return []domain.AccountRating{}, nil
		},
		getByAccountAndDateRangeFunc: func(_ context.Context, _, _ int64, from, to time.Time) ([]domain.AccountDailyStats, error) {
			first, last = from, to
			return []domain.AccountDailyStats{}, nil
		},
	}
	h := handler.New(usecase.NewAccountUsecase(accounts, nil), nil, nil, nil, nil,
		usecase.NewAccountDailyStatsUsecase(repo, accounts), nil, nil, nil, nil)
	r := h.InitRoutes()
	for _, path := range []string{"/analytics/dashboard", "/analytics/accounts", "/accounts/1"} {
		for _, tc := range []struct{ name, query, first, last string }{
			{"default", "", "", ""},
			{"from only", "?from=2020-01-01", "2020-01-01", ""},
			{"to only", "?to=2026-03-01", "2026-01-31", "2026-03-01"},
			{"leap year", "?to=2024-03-01", "2024-02-01", "2024-03-01"},
			{"year boundary", "?to=2026-01-01", "2025-12-03", "2026-01-01"},
			{"single date", "?from=2026-01-01&to=2026-01-01", "2026-01-01", "2026-01-01"},
			{"explicit 31 dates", "?from=2026-01-01&to=2026-01-31", "2026-01-01", "2026-01-31"},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				first, last = time.Time{}, time.Time{}
				before := time.Now().UTC().Truncate(24 * time.Hour)
				w := httptest.NewRecorder()
				r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+tc.query, nil))
				after := time.Now().UTC().Truncate(24 * time.Hour)
				if w.Code != http.StatusOK || first.IsZero() || last.IsZero() {
					t.Fatalf("expected stats query, got status %d and range %v through %v", w.Code, first, last)
				}
				if first.Location() != time.UTC || last.Location() != time.UTC ||
					first != first.Truncate(24*time.Hour) || last != last.Truncate(24*time.Hour) {
					t.Fatalf("expected UTC midnight boundaries, got %v through %v", first, last)
				}
				if tc.last == "" {
					if last != before && last != after {
						t.Errorf("expected today's UTC date, got %v", last)
					}
				} else if last.Format(time.DateOnly) != tc.last {
					t.Errorf("got end date %v, want %s", last, tc.last)
				}
				if tc.first == "" {
					if last.Sub(first) != 29*24*time.Hour {
						t.Errorf("expected 30 inclusive dates, got %v through %v", first, last)
					}
				} else if first.Format(time.DateOnly) != tc.first {
					t.Errorf("got start date %v, want %s", first, tc.first)
				}
			})
		}
	}
}

func TestHandler_GetDashboard_InvalidDates(t *testing.T) {
	r := setupStatsTestRouter(nil)

	t.Run("invalid from format", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, "/analytics/dashboard?from=01-01-2026", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Errorf("expected 400 Bad Request, got %d", w.Code)
		}
	})

	t.Run("from after to", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, "/analytics/dashboard?from=2026-05-10&to=2026-05-01", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Errorf("expected 400 Bad Request, got %d", w.Code)
		}
	})
}

func TestHandler_GetAccountRatings(t *testing.T) {
	t.Run("mock fallback", func(t *testing.T) {
		r := setupStatsTestRouter(nil)

		req, _ := http.NewRequest(http.MethodGet, "/analytics/accounts", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", w.Code)
		}

		var ratings []domain.AccountRating
		if err := json.Unmarshal(w.Body.Bytes(), &ratings); err != nil {
			t.Fatalf("failed to decode response: %v", err)
		}
		if len(ratings) == 0 {
			t.Errorf("expected non-empty ratings in mock fallback")
		}
	})

	t.Run("with usecase", func(t *testing.T) {
		repo := &mockDailyStatsRepoForHandler{
			getAccountRatingsFunc: func(ctx context.Context, companyID int64, from, to time.Time) ([]domain.AccountRating, error) {
				return []domain.AccountRating{
					{
						AccountID:     10,
						Username:      "@alice",
						TotalMessages: 200,
					},
				}, nil
			},
		}
		uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
		r := setupStatsTestRouter(uc)

		req, _ := http.NewRequest(http.MethodGet, "/analytics/accounts?from=2026-02-01&to=2026-02-15", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", w.Code)
		}

		var ratings []domain.AccountRating
		if err := json.Unmarshal(w.Body.Bytes(), &ratings); err != nil {
			t.Fatalf("failed to decode response: %v", err)
		}
		if len(ratings) != 1 || ratings[0].Username != "@alice" {
			t.Errorf("unexpected ratings response: %+v", ratings)
		}
	})
}

func TestHandler_GetAccountByID_WithMetrics(t *testing.T) {
	gin.SetMode(gin.TestMode)

	accounts := rbacAccountRepo{accounts: []domain.Account{
		{ID: 1, CompanyID: 1, EmployeeID: 1, Phone: "+79991112233", Username: "@sales_anna", Status: domain.StatusActive},
	}}

	t.Run("includes aggregated metrics with from/to query params", func(t *testing.T) {
		var capturedFrom, capturedTo time.Time
		statsRepo := &mockDailyStatsRepoForHandler{
			getByAccountAndDateRangeFunc: func(ctx context.Context, companyID, accountID int64, from, to time.Time) ([]domain.AccountDailyStats, error) {
				capturedFrom, capturedTo = from, to
				return []domain.AccountDailyStats{
					{
						AccountID:       accountID,
						MessagesIn:      20,
						MessagesOut:     10,
						ActiveChats:     5,
						NewContacts:     3,
						AvgResponseTime: 2 * time.Minute,
					},
					{
						AccountID:       accountID,
						MessagesIn:      10,
						MessagesOut:     10,
						ActiveChats:     8,
						NewContacts:     2,
						AvgResponseTime: 4 * time.Minute,
					},
				}, nil
			},
		}
		h := handler.New(
			usecase.NewAccountUsecase(accounts, nil),
			nil, nil, nil, nil,
			usecase.NewAccountDailyStatsUsecase(statsRepo, accounts),
			nil, nil, nil, nil,
		)
		r := h.InitRoutes()

		req := httptest.NewRequest(http.MethodGet, "/accounts/1?from=2026-11-01&to=2026-11-15", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d body=%s", w.Code, w.Body.String())
		}
		if capturedFrom.Format("2006-01-02") != "2026-11-01" || capturedTo.Format("2006-01-02") != "2026-11-15" {
			t.Fatalf("unexpected date range passed: %s..%s", capturedFrom, capturedTo)
		}

		var resp usecase.AccountDetails
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if resp.ID != 1 || resp.Phone != "+79991112233" {
			t.Fatalf("unexpected account fields: %+v", resp.Account)
		}
		if resp.Metrics == nil {
			t.Fatal("expected metrics to be populated")
		}
		if resp.Metrics.MessagesIn != 30 || resp.Metrics.MessagesOut != 20 || resp.Metrics.ActiveChats != 8 || resp.Metrics.NewContacts != 5 || resp.Metrics.AvgResponseTime != 3*time.Minute {
			t.Fatalf("unexpected metrics: %+v", resp.Metrics)
		}
	})

	t.Run("omits metrics when stats usecase is nil", func(t *testing.T) {
		h := handler.New(usecase.NewAccountUsecase(accounts, nil), nil, nil, nil, nil, nil, nil, nil, nil, nil)
		r := h.InitRoutes()

		req := httptest.NewRequest(http.MethodGet, "/accounts/1", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d body=%s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), `"metrics"`) {
			t.Fatalf("expected metrics field omitted when stats usecase is nil, got %s", w.Body.String())
		}
	})

	t.Run("returns 400 on invalid date range", func(t *testing.T) {
		h := handler.New(usecase.NewAccountUsecase(accounts, nil), nil, nil, nil, nil, nil, nil, nil, nil, nil)
		r := h.InitRoutes()

		req := httptest.NewRequest(http.MethodGet, "/accounts/1?from=2026-11-20&to=2026-11-10", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d body=%s", w.Code, w.Body.String())
		}
	})
}
