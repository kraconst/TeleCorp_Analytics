package handler_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

const widgetPath = "/analytics/metrics/widgets"
const widgetJSON = `{"title":"Ratio","chart_type":"table","position":2,"query":{"from":"2026-11-01","to":"2026-11-30","group_by":"employee","compare_previous":true,"filters":{"account_ids":[30]},"formula":{"op":"div","left":{"metric":"messages_out"},"right":{"metric":"messages_in"}},"threshold":{"op":"gte","value":0}}}`

type widgetHTTPRepo struct {
	*mockDailyStatsRepoForHandler
	saved *domain.MetricWidget
}

func (r *widgetHTTPRepo) ListMetricWidgets(_ context.Context, companyID int64) ([]domain.MetricWidget, error) {
	if companyID != authCompanyID {
		return nil, domain.ErrForbidden
	}
	if r.saved == nil {
		return nil, nil
	}
	return []domain.MetricWidget{*r.saved}, nil
}

func (r *widgetHTTPRepo) CreateMetricWidget(_ context.Context, w domain.MetricWidget) (*domain.MetricWidget, error) {
	if w.CompanyID != authCompanyID {
		return nil, domain.ErrForbidden
	}
	w.ID = 7
	r.saved = &w
	return &w, nil
}

func (r *widgetHTTPRepo) UpdateMetricWidget(_ context.Context, companyID, id int64, p domain.MetricWidgetPatch) (*domain.MetricWidget, error) {
	if r.saved == nil || r.saved.CompanyID != companyID || r.saved.ID != id {
		return nil, domain.ErrNotFound
	}
	if p.Title != nil {
		r.saved.Title = *p.Title
	}
	if p.Position != nil {
		r.saved.Position = *p.Position
	}
	if p.Query != nil {
		r.saved.Query = *p.Query
	}
	return r.saved, nil
}

func (r *widgetHTTPRepo) DeleteMetricWidget(_ context.Context, companyID, id int64) error {
	if r.saved == nil || r.saved.CompanyID != companyID || r.saved.ID != id {
		return domain.ErrNotFound
	}
	r.saved = nil
	return nil
}

func TestMetricWidgetHTTPOwnerLifecycle(t *testing.T) {
	repo := &widgetHTTPRepo{mockDailyStatsRepoForHandler: &mockDailyStatsRepoForHandler{}}
	h := metricPreviewTestHandler(usecase.NewAccountDailyStatsUsecase(repo, nil))
	users := authTestUsers(t)
	jwt, err := usecase.NewJWT(authTestSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h.SetAuth(usecase.NewAuthUsecase(users, httpAuthCompanyRepo{auth: users}, jwt), true, nil)
	router := h.InitRoutes()
	manager := "Bearer " + authTestLogin(t, router, users.manager.Email)
	owner := "Bearer " + authTestLogin(t, router, users.owner.Email)
	check := func(method, path, body, auth string, status int) *httptest.ResponseRecorder {
		t.Helper()
		response := authHTTPRequest(router, method, widgetPath+path+"?company_id=999", body, "", auth)
		assertAuthStatus(t, response, status)
		return response
	}
	for _, route := range []struct{ method, path, body string }{
		{http.MethodGet, "", ""}, {http.MethodPost, "", widgetJSON},
		{http.MethodPatch, "/7", `{"title":"Changed"}`}, {http.MethodDelete, "/7", ""},
	} {
		check(route.method, route.path, route.body, "", http.StatusUnauthorized)
		check(route.method, route.path, route.body, manager, http.StatusForbidden)
	}
	if empty := check("GET", "", "", owner, 200); strings.TrimSpace(empty.Body.String()) != "[]" {
		t.Fatal(empty.Body.String())
	}
	withFilters := strings.Replace(widgetJSON, `"account_ids":[30]`, `"account_ids":[30],`+metricChatFilters, 1)
	withFilters = strings.Replace(withFilters, `"value":0`, `"value":0,"min_sample":10,"sample_metric":"messages_in","notify":true`, 1)
	created := decodeAuthResponse[domain.MetricWidget](t, check("POST", "", withFilters, owner, 201))
	if threshold := created.Query.Threshold; threshold == nil || !threshold.Notify || threshold.MinSample == nil || *threshold.MinSample != 10 || threshold.SampleMetric != domain.MetricMessagesIn {
		t.Fatalf("missing sample settings: %+v", threshold)
	}
	assertMetricChatFilters(t, created.Query.Filters)
	if !created.Query.ComparePrevious {
		t.Fatal("comparison flag missing from saved widget")
	}
	if created.CompanyID != authCompanyID || created.ID != 7 || created.Position != 2 || created.Query.Formula == nil || created.Query.Formula.Op != domain.MetricDivide || created.Query.Threshold == nil || created.Query.Threshold.Value != 0 || created.Query.Filters == nil || len(created.Query.Filters.AccountIDs) != 1 || created.Query.Filters.AccountIDs[0] != 30 {
		t.Fatalf("created: %+v", created)
	}
	check("PATCH", "/8", `{"title":"Missing"}`, owner, 404)
	check("DELETE", "/0", "", owner, 400)
	check("PATCH", "/bad", `{"position":1}`, owner, 400)
	check("PATCH", "/7", `{"title":"Updated","position":0}`, owner, 200)
	check("PATCH", "/7", `{"query":{"from":"2026-11-01","to":"2026-11-30","metric":"messages_in","filters":{"statuses":null}}}`, owner, 400)
	listed := decodeAuthResponse[[]domain.MetricWidget](t, check("GET", "", "", owner, 200))
	if len(listed) != 1 || listed[0].Title != "Updated" || listed[0].Position != 0 || listed[0].Query.Formula == nil || !listed[0].Query.ComparePrevious {
		t.Fatalf("listed: %+v", listed)
	}
	assertMetricChatFilters(t, listed[0].Query.Filters)
	if listed[0].Query.Threshold == nil || !listed[0].Query.Threshold.Notify {
		t.Fatal("title patch dropped threshold notifications")
	}
	updated := decodeAuthResponse[domain.MetricWidget](t, check("PATCH", "/7",
		`{"query":{"from":"2026-11-01","to":"2026-11-30","metric":"messages_in","filters":{`+metricChatFilters+`}}}`, owner, 200))
	assertMetricChatFilters(t, updated.Query.Filters)
	if updated.Query.Filters.AccountIDs != nil {
		t.Fatal("replaced query retained previous account filter")
	}
	if deleted := check("DELETE", "/7", "", owner, 204); deleted.Body.Len() != 0 {
		t.Fatal("unexpected delete body")
	}
	check("DELETE", "/7", "", owner, 404)
}

func TestMetricWidgetHTTPStrictJSON(t *testing.T) {
	repo := &widgetHTTPRepo{mockDailyStatsRepoForHandler: &mockDailyStatsRepoForHandler{}}
	router := metricPreviewTestHandler(usecase.NewAccountDailyStatsUsecase(repo, nil)).InitRoutes()
	for _, body := range []string{
		"{", "null", "{}", widgetJSON + " {}",
		strings.Replace(widgetJSON, `"title":`, `"company_id":2,"title":`, 1),
		strings.Replace(widgetJSON, `"account_ids"`, `"unknown"`, 1),
		strings.Replace(widgetJSON, `"metric":"messages_out"`, `"extra":1,"metric":"messages_out"`, 1),
		strings.Replace(widgetJSON, `"table"`, `"other"`, 1),
		strings.Replace(widgetJSON, `,"value":0`, "", 1),
		strings.Replace(widgetJSON, `"value":0`, `"value":0,"notify":null`, 1),
		strings.Replace(widgetJSON, `"value":0`, `"value":0,"notify":"true"`, 1),
		strings.Replace(widgetJSON, `"position":2`, `"position":null`, 1),
		strings.Replace(widgetJSON, `"compare_previous":true`, `"compare_previous":1`, 1),
	} {
		assertAuthStatus(t, authHTTPRequest(router, "POST", widgetPath, body, ""), 400)
	}
	for _, body := range []string{"{}", `{"title":null,"position":0}`, `{"query":null}`, `{"id":9}`} {
		assertAuthStatus(t, authHTTPRequest(router, "PATCH", widgetPath+"/7", body, ""), 400)
	}
	assertAuthStatus(t, authHTTPRequest(router, "POST", widgetPath, widgetJSON+strings.Repeat(" ", 1<<20), ""), 413)
	if repo.saved != nil {
		t.Fatal("invalid widget reached storage")
	}
}
