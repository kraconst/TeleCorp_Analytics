package handler_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

const metricChatsPath = "/analytics/metrics/chats"
const metricChatsBody = `{"from":"2026-11-01","to":"2026-11-30","metric":"avg_response_time","group_by":"employee","filters":{"account_ids":[9],` + metricChatFilters + `}}`

type metricChatsHTTPRepo struct {
	*mockDailyStatsRepoForHandler
	companyID int64
	query     domain.MetricChatQuery
	chats     []domain.MetricChat
	err       error
}

func (r *metricChatsHTTPRepo) GetMetricChats(_ context.Context, companyID int64, q domain.MetricChatQuery) ([]domain.MetricChat, error) {
	r.companyID, r.query = companyID, q
	return r.chats, r.err
}

func TestMetricChatsHTTPSourceSelection(t *testing.T) {
	repo := &metricChatsHTTPRepo{mockDailyStatsRepoForHandler: &mockDailyStatsRepoForHandler{}}
	h := metricPreviewTestHandler(usecase.NewAccountDailyStatsUsecase(repo, nil))
	users := authTestUsers(t)
	jwt, err := usecase.NewJWT(authTestSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h.SetAuth(usecase.NewAuthUsecase(users, httpAuthCompanyRepo{auth: users}, jwt), true, nil)
	router := h.InitRoutes()
	const path = metricChatsPath + "?company_id=999&group_key=12&after_id=7"
	assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, path, metricChatsBody, ""), http.StatusUnauthorized)
	manager := authTestLogin(t, router, users.manager.Email)
	assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, path, metricChatsBody, "", "Bearer "+manager), http.StatusForbidden)
	if repo.companyID != 0 {
		t.Fatal("unauthorized request reached storage")
	}

	owner := "Bearer " + authTestLogin(t, router, users.owner.Email)
	for id := int64(8); id <= 58; id++ {
		repo.chats = append(repo.chats, domain.MetricChat{ChatID: id, ContactName: "Test", AccountLabel: "QA"})
	}
	response := authHTTPRequest(router, http.MethodPost, path, metricChatsBody, "", owner)
	assertAuthStatus(t, response, http.StatusOK)
	q := repo.query
	assertMetricChatFilters(t, &q.Filters)
	if repo.companyID != authCompanyID || q.GroupKey != "12" || q.GroupBy != "employee" || q.AfterID != 7 || q.Limit != 51 ||
		len(q.Metrics) != 1 || q.Metrics[0] != domain.MetricAvgResponseTime || len(q.Filters.AccountIDs) != 1 || q.Filters.AccountIDs[0] != 9 ||
		q.From.Format(time.DateOnly) != "2026-11-01" || q.To.Format(time.DateOnly) != "2026-11-30" {
		t.Fatalf("incorrect company %d or selection %+v", repo.companyID, q)
	}
	page := decodeAuthResponse[domain.MetricChatPage](t, response)
	if len(page.Chats) != 50 || page.Chats[0] != repo.chats[0] || page.NextAfterID != 57 {
		t.Fatalf("incorrect page %+v", page)
	}
	repo.chats = nil
	response = authHTTPRequest(router, http.MethodPost, metricChatsPath, metricChatsBody, "", owner)
	assertAuthStatus(t, response, http.StatusOK)
	if repo.query.GroupKey != "" || repo.query.AfterID != 0 || response.Body.String() != `{"chats":[]}` {
		t.Fatalf("unexpected empty total %s", response.Body.String())
	}
}

func TestMetricChatsHTTPValidationAndErrors(t *testing.T) {
	repo := &metricChatsHTTPRepo{mockDailyStatsRepoForHandler: &mockDailyStatsRepoForHandler{}}
	router := metricPreviewTestHandler(usecase.NewAccountDailyStatsUsecase(repo, nil)).InitRoutes()
	for _, query := range []string{"after_id=", "after_id=-1", "after_id=0", "after_id=1&after_id=2", "after_id=9223372036854775808", "group_key=%zz", "group_key=12&group_key=13", "group_key=unknown", "group=12"} {
		t.Run(query, func(t *testing.T) {
			assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, metricChatsPath+"?"+query, metricChatsBody, ""), http.StatusBadRequest)
		})
	}
	for _, body := range []string{"{", metricChatsBody + " {}", strings.Replace(metricChatsBody, `"filters"`, `"compare_previous":true,"filters"`, 1), strings.Replace(metricChatsBody, `"account_ids"`, `"account_id"`, 1)} {
		assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, metricChatsPath, body, ""), http.StatusBadRequest)
	}
	for _, filters := range []string{`"statuses":null`, `"tag_ids":[7,null]`, `"alert_types":null`} {
		body := strings.Replace(metricChatsBody, metricChatFilters, filters, 1)
		assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, metricChatsPath, body, ""), http.StatusBadRequest)
	}
	if repo.companyID != 0 {
		t.Fatal("invalid request reached storage")
	}
	for err, code := range map[error]int{
		domain.ErrForbidden: 403, domain.ErrNotFound: 404, domain.ErrConflict: 409, domain.ErrUnavailable: 503, errors.New("private storage error"): 500,
	} {
		repo.err = err
		response := authHTTPRequest(router, http.MethodPost, metricChatsPath, metricChatsBody, "")
		assertAuthStatus(t, response, code)
		if strings.Contains(response.Body.String(), "private storage error") {
			t.Fatal("storage details leaked")
		}
	}
}
