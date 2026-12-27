package handler_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/handler"
	"github.com/kraconst/GO_server/internal/usecase"
)

const metricPreviewPath = "/analytics/metrics/query"
const metricChatFilters = `"statuses":["new_lead","negotiation"],"tag_ids":[3,7],"alert_types":["urgent","custom"]`

func assertMetricChatFilters(t *testing.T, filters *domain.MetricFilters) {
	t.Helper()
	if filters == nil || !slices.Equal(filters.Statuses, []string{"new_lead", "negotiation"}) ||
		!slices.Equal(filters.TagIDs, []int64{3, 7}) || !slices.Equal(filters.AlertTypes, []string{"urgent", "custom"}) {
		t.Fatalf("unexpected chat filters: %+v", filters)
	}
}

func metricPreviewTestHandler(stats *usecase.AccountDailyStatsUsecase) *handler.Handler {
	gin.SetMode(gin.TestMode)
	h := handler.New(nil, nil, nil, nil, nil, stats, nil, nil, nil, nil)
	h.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	return h
}

func TestMetricPreviewHTTPRequiresOwnerAndUsesClaimsTenant(t *testing.T) {
	var calls int
	repo := &mockDailyStatsRepoForHandler{getDashboardFunc: func(_ context.Context, companyID int64, from, to time.Time) (*domain.DashboardStats, error) {
		calls++
		if companyID != authCompanyID || from.Format(time.DateOnly) != "2026-11-01" || to.Format(time.DateOnly) != "2026-11-30" {
			t.Fatalf("dashboard called with company %d and period %s through %s", companyID, from, to)
		}
		return &domain.DashboardStats{MessagesIn: 4, MessagesOut: 6}, nil
	}}
	h := metricPreviewTestHandler(usecase.NewAccountDailyStatsUsecase(repo, nil))
	authRepo := authTestUsers(t)
	jwt, err := usecase.NewJWT(authTestSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h.SetAuth(usecase.NewAuthUsecase(authRepo, httpAuthCompanyRepo{auth: authRepo}, jwt), true, nil)
	router := h.InitRoutes()

	const request = `{"from":"2026-11-01","to":"2026-11-30","group_by":"none","formula":{"op":"div","left":{"metric":"messages_out"},"right":{"metric":"messages_in"}},"threshold":{"op":"gte","value":1.5}}`
	const path = metricPreviewPath + "?company_id=999"
	assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, path, request, ""), http.StatusUnauthorized)
	manager := authTestLogin(t, router, authRepo.manager.Email)
	assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, path, request, "", "Bearer "+manager), http.StatusForbidden)
	if calls != 0 {
		t.Fatalf("dashboard called %d times without owner authorization", calls)
	}

	owner := authTestLogin(t, router, authRepo.owner.Email)
	response := authHTTPRequest(router, http.MethodPost, path, request+"\n", "", "Bearer "+owner)
	assertAuthStatus(t, response, http.StatusOK)
	preview := decodeAuthResponse[domain.MetricPreview](t, response)
	if calls != 1 || preview.Comparison != nil || preview.Total == nil || *preview.Total != 1.5 || preview.Unit != "number" || preview.Series == nil || len(preview.Series) != 0 || preview.ThresholdTriggered == nil || !*preview.ThresholdTriggered {
		t.Fatalf("unexpected formula preview: %s (dashboard calls: %d)", response.Body.String(), calls)
	}
}

type employeeMetricsHTTPRepo struct {
	*mockDailyStatsRepoForHandler
	companyID int64
	filters   domain.MetricFilters
}

func (r *employeeMetricsHTTPRepo) GetEmployeeMetrics(_ context.Context, companyID int64, from, to time.Time, filters domain.MetricFilters) (*domain.EmployeeMetricRows, error) {
	r.companyID, r.filters = companyID, filters
	row := domain.AssignmentMetrics{
		AccountID: 9, EmployeeID: 12, EmployeeName: "Alex", FromTime: from, ToTime: &to,
		MessagesIn: 5, MessagesOut: 2,
		ResponseCount: 2, AvgResponseSeconds: 8, MaxResponseSeconds: 12.5,
		TotalChats: 4, UnansweredChats: 1,
	}
	if from.Format(time.DateOnly) == "2026-10-02" && to.Format(time.DateOnly) == "2026-10-31" {
		row.MessagesIn = 2
	}
	return &domain.EmployeeMetricRows{
		Total: row, Employees: []domain.AssignmentMetrics{row}, Assignments: []domain.AssignmentMetrics{row},
	}, nil
}

func TestMetricPreviewHTTPMaxResponseAndCurrentChats(t *testing.T) {
	repo := &employeeMetricsHTTPRepo{mockDailyStatsRepoForHandler: &mockDailyStatsRepoForHandler{}}
	router := metricPreviewTestHandler(usecase.NewAccountDailyStatsUsecase(repo, nil)).InitRoutes()
	for _, tc := range []struct {
		metric, unit string
		value        float64
		sample       int
	}{
		{"max_response_time", "seconds", 12.5, 2},
		{"total_chats", "count", 4, 4},
		{"overdue_share", "percent", 25, 4},
	} {
		t.Run(tc.metric, func(t *testing.T) {
			request := `{"from":"2026-11-01","to":"2026-11-30","metric":"` + tc.metric + `","group_by":"employee","filters":{"account_ids":[9]},"threshold":{"op":"gt","value":0,"min_sample":2}}`
			response := authHTTPRequest(router, http.MethodPost, metricPreviewPath, request, "")
			assertAuthStatus(t, response, http.StatusOK)
			p := decodeAuthResponse[domain.MetricPreview](t, response)
			if string(p.Metric) != tc.metric || p.Total == nil || *p.Total != tc.value || p.Unit != tc.unit ||
				p.SampleSize == nil || *p.SampleSize != tc.sample || p.ThresholdTriggered == nil || !*p.ThresholdTriggered ||
				len(p.Series) != 1 || p.Series[0].Value == nil || *p.Series[0].Value != tc.value ||
				len(p.Assignments) != 1 || p.Assignments[0].MaxResponseSeconds != 12.5 || p.Assignments[0].TotalChats != 4 {
				t.Fatalf("unexpected metric preview: %s", response.Body.String())
			}
		})
	}
}

func TestMetricPreviewHTTPEmployeeAssignments(t *testing.T) {
	repo := &employeeMetricsHTTPRepo{mockDailyStatsRepoForHandler: &mockDailyStatsRepoForHandler{}}
	h := metricPreviewTestHandler(usecase.NewAccountDailyStatsUsecase(repo, nil))
	authRepo := authTestUsers(t)
	jwt, err := usecase.NewJWT(authTestSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h.SetAuth(usecase.NewAuthUsecase(authRepo, httpAuthCompanyRepo{auth: authRepo}, jwt), true, nil)
	router := h.InitRoutes()
	const request = `{"from":"2026-11-01","to":"2026-11-30","metric":"total_messages","group_by":"employee","compare_previous":true,"filters":{"employee_ids":[12],"account_ids":[9],` + metricChatFilters + `}}`
	const path = metricPreviewPath + "?company_id=999"
	manager := authTestLogin(t, router, authRepo.manager.Email)
	assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, path, request, "", "Bearer "+manager), http.StatusForbidden)
	if repo.companyID != 0 {
		t.Fatal("unauthorized request reached the repository")
	}
	owner := authTestLogin(t, router, authRepo.owner.Email)
	response := authHTTPRequest(router, http.MethodPost, path, request, "", "Bearer "+owner)
	assertAuthStatus(t, response, http.StatusOK)
	assertMetricChatFilters(t, &repo.filters)
	if repo.companyID != authCompanyID || len(repo.filters.EmployeeIDs) != 1 || repo.filters.EmployeeIDs[0] != 12 ||
		len(repo.filters.AccountIDs) != 1 || repo.filters.AccountIDs[0] != 9 {
		t.Fatalf("unexpected company %d and filters %+v", repo.companyID, repo.filters)
	}
	preview := decodeAuthResponse[domain.MetricPreview](t, response)
	if len(preview.Series) != 1 || preview.Series[0].Key != "12" || preview.Series[0].Label != "Alex" ||
		preview.Series[0].Value == nil || *preview.Series[0].Value != 7 ||
		len(preview.Assignments) != 1 || preview.Assignments[0].AccountID != 9 || preview.Assignments[0].EmployeeID != 12 {
		t.Fatalf("unexpected employee preview: %s", response.Body.String())
	}
	c := preview.Comparison
	if c == nil || c.From != "2026-10-02" || c.To != "2026-10-31" ||
		c.Total == nil || *c.Total != 4 || c.Delta == nil || *c.Delta != 3 ||
		c.Percent == nil || *c.Percent != 75 || len(c.Series) != 1 ||
		c.Series[0].Key != "12" || c.Series[0].Value == nil || *c.Series[0].Value != 4 {
		t.Fatalf("unexpected employee comparison: %s", response.Body.String())
	}
}

func TestMetricPreviewHTTPValidatesRequest(t *testing.T) {
	repo := &mockDailyStatsRepoForHandler{getDashboardFunc: func(context.Context, int64, time.Time, time.Time) (*domain.DashboardStats, error) {
		t.Fatal("invalid request reached dashboard repository")
		return nil, nil
	}}
	router := metricPreviewTestHandler(usecase.NewAccountDailyStatsUsecase(repo, nil)).InitRoutes()
	const base = `{"from":"2026-11-01","to":"2026-11-30","metric":"messages_in"`
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"malformed JSON", base, http.StatusBadRequest},
		{"null root", `null`, http.StatusBadRequest},
		{"missing from", `{"to":"2026-11-30","metric":"messages_in"}`, http.StatusBadRequest},
		{"missing to", `{"from":"2026-11-01","metric":"messages_in"}`, http.StatusBadRequest},
		{"invalid date", `{"from":"2026-11-31","to":"2026-11-30","metric":"messages_in"}`, http.StatusBadRequest},
		{"unknown top-level field", base + `,"other":{}}`, http.StatusBadRequest},
		{"empty filters", base + `,"filters":{}}`, http.StatusBadRequest},
		{"null filters", base + `,"filters":null}`, http.StatusBadRequest},
		{"null employee filter", base + `,"filters":{"employee_ids":null,"account_ids":[30]}}`, http.StatusBadRequest},
		{"null account filter", base + `,"filters":{"account_ids":null,"employee_ids":[12]}}`, http.StatusBadRequest},
		{"null statuses", base + `,"filters":{"account_ids":[9],"statuses":null}}`, http.StatusBadRequest},
		{"null tag filter", base + `,"filters":{"account_ids":[9],"tag_ids":null}}`, http.StatusBadRequest},
		{"null alert types", base + `,"filters":{"account_ids":[9],"alert_types":null}}`, http.StatusBadRequest},
		{"null entry", base + `,"filters":{"statuses":["negotiation",null]}}`, http.StatusBadRequest},
		{"wrong tag type", base + `,"filters":{"tag_ids":["7"]}}`, http.StatusBadRequest},
		{"invalid alert type", base + `,"filters":{"alert_types":["personal_chat"]}}`, http.StatusBadRequest},
		{"empty statuses", base + `,"filters":{"statuses":[],"tag_ids":[7]}}`, http.StatusBadRequest},
		{"unknown filter", base + `,"filters":{"account_ids":[9],"other":true}}`, http.StatusBadRequest},
		{"invalid employee ID", base + `,"filters":{"employee_ids":[0]}}`, http.StatusBadRequest},
		{"duplicate account ID", base + `,"filters":{"account_ids":[9,9]}}`, http.StatusBadRequest},
		{"empty employee filter", base + `,"filters":{"employee_ids":[],"account_ids":[9]}}`, http.StatusBadRequest},
		{"unknown formula field", `{"from":"2026-11-01","to":"2026-11-30","formula":{"op":"add","left":{"value":1,"extra":true},"right":{"value":2}}}`, http.StatusBadRequest},
		{"unknown threshold field", base + `,"threshold":{"op":"gte","value":0,"extra":true}}`, http.StatusBadRequest},
		{"missing threshold value", base + `,"threshold":{"op":"gte"}}`, http.StatusBadRequest},
		{"null threshold value", base + `,"threshold":{"op":"gte","value":null}}`, http.StatusBadRequest},
		{"null notification flag", base + `,"threshold":{"op":"gte","value":1,"notify":null}}`, http.StatusBadRequest},
		{"extra JSON object", base + `} {}`, http.StatusBadRequest},
		{"trailing data", base + `}!`, http.StatusBadRequest},
		{"unsupported grouping", base + `,"group_by":"unknown"}`, http.StatusBadRequest},
		{"live share by day", `{"from":"2026-11-01","to":"2026-11-30","metric":"overdue_share","group_by":"day"}`, http.StatusBadRequest},
		{"compare current chats", `{"from":"2026-11-01","to":"2026-11-30","metric":"total_chats","compare_previous":true}`, http.StatusBadRequest},
		{"null comparison", base + `,"compare_previous":null}`, http.StatusBadRequest},
		{"invalid comparison", base + `,"compare_previous":"true"}`, http.StatusBadRequest},
		{"metric and formula", base + `,"formula":{"value":1}}`, http.StatusBadRequest},
		{"oversized body", base + `}` + strings.Repeat(" ", 1<<20), http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := authHTTPRequest(router, http.MethodPost, metricPreviewPath, tc.body, "")
			assertAuthStatus(t, response, tc.want)
			if decodeAuthResponse[map[string]string](t, response)["error"] == "" {
				t.Fatalf("missing error in response: %s", response.Body.String())
			}
		})
	}
}

func TestMetricPreviewHTTPMissingTotalAndBackendFailure(t *testing.T) {
	const request = `{"from":"2026-11-01","to":"2026-11-30","formula":{"op":"div","left":{"metric":"messages_out"},"right":{"metric":"messages_in"}},"threshold":{"op":"gte","value":0}}`
	repo := &mockDailyStatsRepoForHandler{getDashboardFunc: func(_ context.Context, companyID int64, _, _ time.Time) (*domain.DashboardStats, error) {
		if companyID != 1 {
			return nil, errors.New("internal storage error details")
		}
		return &domain.DashboardStats{}, nil
	}}
	router := metricPreviewTestHandler(usecase.NewAccountDailyStatsUsecase(repo, nil)).InitRoutes()
	response := authHTTPRequest(router, http.MethodPost, metricPreviewPath, request, "")
	assertAuthStatus(t, response, http.StatusOK)
	preview := decodeAuthResponse[map[string]any](t, response)
	if total, present := preview["total"]; !present || total != nil || preview["threshold_triggered"] != false {
		t.Fatalf("expected explicit null total and a false threshold: %s", response.Body.String())
	}

	response = authHTTPRequest(router, http.MethodPost, metricPreviewPath+"?company_id=2", request, "")
	assertAuthStatus(t, response, http.StatusInternalServerError)
	if decodeAuthResponse[map[string]string](t, response)["error"] != "internal server error" {
		t.Fatalf("unexpected backend error response: %s", response.Body.String())
	}
}
