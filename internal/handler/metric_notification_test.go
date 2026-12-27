package handler_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type metricNotificationHTTPRepo struct {
	*mockDailyStatsRepoForHandler
	usecase.MetricNotificationRepository
	ownerID, throughID int64
	calls              int
	err                error
}

func (r *metricNotificationHTTPRepo) ListMetricNotifications(_ context.Context, companyID, userID, beforeID int64, limit int) (*domain.MetricNotificationPage, error) {
	r.calls++
	if companyID != authCompanyID || userID != r.ownerID {
		return nil, domain.ErrForbidden
	}
	if beforeID == 7 {
		return &domain.MetricNotificationPage{}, nil
	}
	if beforeID != 0 {
		return nil, domain.ErrValidation
	}
	return &domain.MetricNotificationPage{
		Items: []domain.MetricNotification{{ID: 7, Title: "Ratio"}}, Unread: 1, NextBeforeID: 7,
	}, r.err
}

func (r *metricNotificationHTTPRepo) MarkMetricNotificationsRead(_ context.Context, companyID, userID, throughID int64) error {
	r.calls++
	if companyID != authCompanyID || userID != r.ownerID {
		return domain.ErrForbidden
	}
	r.throughID = throughID
	return r.err
}

func TestMetricNotificationHTTPOwnerScope(t *testing.T) {
	users := authTestUsers(t)
	repo := &metricNotificationHTTPRepo{
		mockDailyStatsRepoForHandler: &mockDailyStatsRepoForHandler{}, ownerID: users.owner.ID,
	}
	h := metricPreviewTestHandler(usecase.NewAccountDailyStatsUsecase(repo, nil))
	jwt, err := usecase.NewJWT(authTestSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h.SetAuth(usecase.NewAuthUsecase(users, httpAuthCompanyRepo{auth: users}, jwt), true, nil)
	router := h.InitRoutes()
	manager := "Bearer " + authTestLogin(t, router, users.manager.Email)
	owner := "Bearer " + authTestLogin(t, router, users.owner.Email)
	check := func(method, suffix, body, token string, status int) *httptest.ResponseRecorder {
		t.Helper()
		resp := authHTTPRequest(router, method, "/analytics/metrics/notifications"+suffix, body, "", token)
		assertAuthStatus(t, resp, status)
		return resp
	}
	const valid = `{"through_id":7}`
	for token, status := range map[string]int{"": 401, manager: 403} {
		check("GET", "", "", token, status)
		check("POST", "/read", valid, token, status)
	}
	for _, id := range []string{"", "0", "-1", "abc", "7&before_id=8", "9223372036854775808"} {
		check("GET", "?before_id="+id, "", owner, 400)
	}
	for _, body := range []string{"", "{", "null", "{}", valid + " {}", `{"through_id":null}`, `{"through_id":"7"}`,
		`{"through_id":0}`, `{"through_id":-1}`, `{"through_id":7,"user_id":9}`, `{"through_id":7,"company_id":9}`} {
		check("POST", "/read", body, owner, 400)
	}
	check("POST", "/read", valid+strings.Repeat(" ", 1<<20), owner, 413)
	if repo.calls != 0 {
		t.Fatal("invalid requests reached storage")
	}
	const forged = "?company_id=999&user_id=999"
	page := decodeAuthResponse[domain.MetricNotificationPage](t, check("GET", forged, "", owner, 200))
	if len(page.Items) != 1 || page.Items[0].ID != 7 || page.Unread != 1 || page.NextBeforeID != 7 {
		t.Fatalf("unexpected page: %+v", page)
	}
	empty := decodeAuthResponse[domain.MetricNotificationPage](t, check("GET", "?before_id=7", "", owner, 200))
	if empty.Items == nil || len(empty.Items) != 0 {
		t.Fatal("empty page must contain an empty array")
	}
	if resp := check("POST", "/read"+forged, valid, owner, 204); resp.Body.Len() != 0 || repo.throughID != 7 {
		t.Fatal("expected read acknowledgement through 7")
	}
	for err, status := range map[error]int{domain.ErrForbidden: 403, domain.ErrNotFound: 404, domain.ErrConflict: 409, domain.ErrUnavailable: 503} {
		repo.err = err
		check("GET", "", "", owner, status)
		check("POST", "/read", valid, owner, status)
	}
}
