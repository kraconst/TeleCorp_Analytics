package handler_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type metricHistoryHTTPRepo struct {
	*mockDailyStatsRepoForHandler
	companyID int64
	err       error
}

func (r *metricHistoryHTTPRepo) GetMetricHistory(_ context.Context, companyID int64, _, _ time.Time, _ string, _ domain.MetricFilters, _ bool) (map[string]domain.AssignmentMetrics, error) {
	r.companyID = companyID
	return map[string]domain.AssignmentMetrics{
		"2026-11-01": {ResponseCount: 9, AvgResponseSeconds: 3601},
		"2026-11-02": {ResponseCount: 10, AvgResponseSeconds: 3601},
	}, r.err
}

func TestMetricHistoryHTTP(t *testing.T) {
	repo := &metricHistoryHTTPRepo{mockDailyStatsRepoForHandler: &mockDailyStatsRepoForHandler{}}
	h := metricPreviewTestHandler(usecase.NewAccountDailyStatsUsecase(repo, nil))
	users := authTestUsers(t)
	jwt, err := usecase.NewJWT(authTestSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h.SetAuth(usecase.NewAuthUsecase(users, httpAuthCompanyRepo{auth: users}, jwt), true, nil)
	router := h.InitRoutes()
	const path = "/analytics/metrics/history?company_id=999"
	const prefix = `{"from":"2026-11-01","to":"2026-11-03","metric":"avg_response_time"`
	const base = prefix + `,"threshold":{"op":"gt","value":3600,`
	const body = base + `"min_sample":10}}`
	assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, path, body, ""), 401)
	manager := "Bearer " + authTestLogin(t, router, users.manager.Email)
	assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, path, body, "", manager), 403)
	owner := "Bearer " + authTestLogin(t, router, users.owner.Email)
	for _, bad := range []string{"{", prefix + "}", base + `"min_sample":null}}`, base + `"min_sample":1.5}}`, base + `"min_sample":0}}`, base + `"min_sample":10,"sample_metric":null}}`, base + `"min_sample":10,"sample_metric":""}}`, base + `"min_sample":10,"sample_metric":5}}`} {
		assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, path, bad, "", owner), 400)
	}
	if repo.companyID != 0 {
		t.Fatal("invalid requests reached storage")
	}
	response := authHTTPRequest(router, http.MethodPost, path, body, "", owner)
	assertAuthStatus(t, response, 200)
	history := decodeAuthResponse[domain.MetricThresholdHistory](t, response)
	if repo.companyID != authCompanyID || history.TriggeredDays != 1 || history.InsufficientDays != 1 || history.MissingDays != 1 || len(history.Days) != 3 || history.Days[1].Status != "triggered" {
		t.Fatalf("unexpected company %d or history: %s", repo.companyID, response.Body)
	}
	repo.err = domain.ErrUnavailable
	assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, path, body, "", owner), 503)
}
