package handler_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/handler"
	"github.com/kraconst/GO_server/internal/usecase"
)

// searchServiceStub запоминает, что handler передал в сервис поиска (RFC 09).
type searchServiceStub struct {
	result  domain.MessageSearchResult
	reindex domain.ReindexResult
	err     error

	searchCalls  int
	reindexCalls int
	companyID    int64
	query        domain.MessageSearchQuery
	claims       domain.AuthClaims
	hasClaims    bool
}

func (s *searchServiceStub) Search(ctx context.Context, companyID int64, q domain.MessageSearchQuery) (domain.MessageSearchResult, error) {
	s.searchCalls++
	s.companyID, s.query = companyID, q
	s.claims, s.hasClaims = domain.AuthClaimsFrom(ctx)
	return s.result, s.err
}

func (s *searchServiceStub) Reindex(ctx context.Context, companyID int64) (domain.ReindexResult, error) {
	s.reindexCalls++
	s.companyID = companyID
	s.claims, s.hasClaims = domain.AuthClaimsFrom(ctx)
	return s.reindex, s.err
}

type searchHTTPFixture struct {
	router  http.Handler
	owner   string
	manager string
}

// newSearchHTTPFixture собирает роутер с обязательной JWT-аутентификацией.
// install вызывается до InitRoutes; nil — сервис поиска не подключается.
func newSearchHTTPFixture(t *testing.T, install func(*handler.Handler)) searchHTTPFixture {
	t.Helper()
	users := authTestUsers(t)
	jwt, err := usecase.NewJWT(authTestSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h := handler.New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.SetAuth(usecase.NewAuthUsecase(users, httpAuthCompanyRepo{auth: users}, jwt), true, nil)
	if install != nil {
		install(h)
	}
	router := setupTestRouter(h)
	return searchHTTPFixture{
		router:  router,
		owner:   "Bearer " + authTestLogin(t, router, users.owner.Email),
		manager: "Bearer " + authTestLogin(t, router, users.manager.Email),
	}
}

func withSearch(service handler.SearchService) func(*handler.Handler) {
	return func(h *handler.Handler) { h.SetSearch(service) }
}

// assertSearchQuery сравнивает запросы через JSON: указатели раскрываются, а даты
// сравниваются вместе с зоной (UTC сериализуется с суффиксом Z).
func assertSearchQuery(t *testing.T, got, want domain.MessageSearchQuery) {
	t.Helper()
	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("service query = %s, want %s", gotJSON, wantJSON)
	}
}

func TestSearchMessagesHTTPPassesParsedQueryAndScope(t *testing.T) {
	sentAt := time.Date(2026, 12, 3, 9, 30, 0, 0, time.UTC)
	stub := &searchServiceStub{result: domain.MessageSearchResult{
		ModeUsed: domain.SearchModeHybrid,
		Items: []domain.MessageSearchItem{{
			ChatID: 7, MessageID: 70, AccountID: 5, ContactName: "Иван", Snippet: "договор подписан", SentAt: sentAt, Score: 0.25,
		}},
	}}
	f := newSearchHTTPFixture(t, withSearch(stub))

	t.Run("owner with every filter", func(t *testing.T) {
		params := url.Values{
			"q": {"  договоры  "}, "mode": {"hybrid"}, "account_id": {"5"}, "employee_id": {"6"}, "chat_id": {"7"},
			"from": {"2026-12-01"}, "to": {"2026-12-14"}, "limit": {"10"}, "company_id": {"99"},
		}
		res := authHTTPRequest(f.router, http.MethodGet, "/search/messages?"+params.Encode(), "", "", f.owner)
		assertAuthStatus(t, res, http.StatusOK)
		if res.Header().Get("X-Request-ID") == "" {
			t.Fatal("search response lost X-Request-ID")
		}
		if stub.searchCalls != 1 || stub.companyID != authCompanyID {
			t.Fatalf("calls=%d companyID=%d, want one call for company %d", stub.searchCalls, stub.companyID, authCompanyID)
		}
		if !stub.hasClaims || stub.claims.Role != domain.RoleOwner || stub.claims.CompanyID != authCompanyID {
			t.Fatalf("service context lost owner claims: %+v (present=%v)", stub.claims, stub.hasClaims)
		}
		accountID, employeeID, chatID := int64(5), int64(6), int64(7)
		from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		to := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
		assertSearchQuery(t, stub.query, domain.MessageSearchQuery{
			Query: "  договоры  ", Mode: domain.SearchModeHybrid, AccountID: &accountID, EmployeeID: &employeeID,
			ChatID: &chatID, From: &from, To: &to, Limit: 10,
		})

		got := decodeAuthResponse[domain.MessageSearchResult](t, res)
		if got.ModeUsed != domain.SearchModeHybrid || got.Degraded || len(got.Items) != 1 {
			t.Fatalf("unexpected search response: %s", res.Body)
		}
		item := got.Items[0]
		if item.ChatID != 7 || item.MessageID != 70 || item.AccountID != 5 || item.ContactName != "Иван" ||
			item.Snippet != "договор подписан" || !item.SentAt.Equal(sentAt) || item.Score != 0.25 {
			t.Fatalf("unexpected search item: %+v", item)
		}
		raw := decodeAuthResponse[struct {
			Items []map[string]json.RawMessage `json:"items"`
		}](t, res)
		keys := make([]string, 0, len(raw.Items[0]))
		for key := range raw.Items[0] {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		if want := []string{"account_id", "chat_id", "contact_name", "message_id", "score", "sent_at", "snippet"}; !slices.Equal(keys, want) {
			t.Fatalf("search item fields = %v, want %v", keys, want)
		}
		if !strings.Contains(res.Body.String(), `"sent_at":"2026-12-03T09:30:00Z"`) {
			t.Fatalf("sent_at is not RFC 3339 UTC: %s", res.Body)
		}
	})

	t.Run("manager without filters", func(t *testing.T) {
		res := authHTTPRequest(f.router, http.MethodGet, "/search/messages?q=invoice&company_id=99", "", "", f.manager)
		assertAuthStatus(t, res, http.StatusOK)
		if stub.searchCalls != 2 || stub.companyID != authCompanyID {
			t.Fatalf("calls=%d companyID=%d, want second call for company %d", stub.searchCalls, stub.companyID, authCompanyID)
		}
		if !stub.hasClaims || stub.claims.Role != domain.RoleManager || stub.claims.EmployeeID == nil || *stub.claims.EmployeeID != 32 {
			t.Fatalf("service context lost manager claims: %+v (present=%v)", stub.claims, stub.hasClaims)
		}
		assertSearchQuery(t, stub.query, domain.MessageSearchQuery{Query: "invoice"})
	})
}

func TestSearchMessagesHTTPRejectsMalformedParameters(t *testing.T) {
	stub := &searchServiceStub{}
	f := newSearchHTTPFixture(t, withSearch(stub))
	for _, query := range []string{
		"account_id=0", "account_id=abc", "account_id=-3", "employee_id=0", "employee_id=1.5",
		"chat_id=0", "chat_id=abc", "chat_id=9223372036854775808",
		"from=2026-13-01", "to=2026-02-30", "from=2026-1-01", "to=01.12.2026", "from=2026-12-01T00:00:00Z",
		"limit=abc", "limit=0", "limit=-1", "limit=2.5",
	} {
		t.Run(query, func(t *testing.T) {
			for _, bearer := range []string{f.owner, f.manager} {
				res := authHTTPRequest(f.router, http.MethodGet, "/search/messages?q=invoice&"+query, "", "", bearer)
				assertAuthStatus(t, res, http.StatusBadRequest)
				assertErrorBody(t, res)
			}
		})
	}
	if stub.searchCalls != 0 {
		t.Fatalf("service called %d times for malformed parameters", stub.searchCalls)
	}
}

func TestSearchHTTPMapsServiceErrors(t *testing.T) {
	validationErr := fmt.Errorf("%w: search query is required", domain.ErrValidation)
	for _, tc := range []struct {
		name   string
		err    error
		status int
		msg    string
	}{
		{"validation", validationErr, http.StatusBadRequest, validationErr.Error()},
		{"forbidden", domain.ErrForbidden, http.StatusForbidden, domain.ErrForbidden.Error()},
		{"unavailable", fmt.Errorf("%w: http://admin:%s@opensearch:9200 refused", domain.ErrUnavailable, secretMarker), http.StatusServiceUnavailable, "service unavailable"},
		{"bad gateway", fmt.Errorf("%w: vector length mismatch from provider %s", domain.ErrBadGateway, secretMarker), http.StatusBadGateway, "bad gateway"},
		{"unexpected", fmt.Errorf("search repository failed: %s", secretMarker), http.StatusInternalServerError, "internal server error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &searchServiceStub{err: tc.err}
			f := newSearchHTTPFixture(t, withSearch(stub))
			for _, req := range []struct{ method, path string }{
				{http.MethodGet, "/search/messages?q=invoice&mode=vector"},
				{http.MethodPost, "/search/reindex"},
			} {
				res := authHTTPRequest(f.router, req.method, req.path, "", "", f.owner)
				assertAuthStatus(t, res, tc.status)
				if msg := assertErrorBody(t, res); msg != tc.msg || strings.Contains(res.Body.String(), secretMarker) {
					t.Fatalf("%s %s error body = %s, want %q without provider details", req.method, req.path, res.Body, tc.msg)
				}
			}
			if stub.searchCalls != 1 || stub.reindexCalls != 1 {
				t.Fatalf("search calls=%d reindex calls=%d, want 1 and 1", stub.searchCalls, stub.reindexCalls)
			}
		})
	}
}

func TestSearchMessagesHTTPEmptyResultIsArray(t *testing.T) {
	stub := &searchServiceStub{}
	f := newSearchHTTPFixture(t, withSearch(stub))
	for _, tc := range []struct {
		name  string
		items []domain.MessageSearchItem
	}{
		{"nil items from service", nil},
		{"empty items from service", []domain.MessageSearchItem{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub.result = domain.MessageSearchResult{ModeUsed: domain.SearchModePostgres, Degraded: true, Items: tc.items}
			res := authHTTPRequest(f.router, http.MethodGet, "/search/messages?q=nothing", "", "", f.manager)
			assertAuthStatus(t, res, http.StatusOK)
			body := res.Body.String()
			if !strings.Contains(body, `"items":[]`) || strings.Contains(body, "null") ||
				!strings.Contains(body, `"mode_used":"postgres"`) || !strings.Contains(body, `"degraded":true`) {
				t.Fatalf("empty search response = %s, want items [] with postgres degraded mode", body)
			}
		})
	}
}

func TestSearchHTTPWithoutServiceReturns503(t *testing.T) {
	for _, tc := range []struct {
		name    string
		install func(*handler.Handler)
	}{
		{"never installed", nil},
		{"nil interface", withSearch(nil)},
		{"typed nil stub", withSearch((*searchServiceStub)(nil))},
		{"typed nil usecase", withSearch((*usecase.SearchUsecase)(nil))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSearchHTTPFixture(t, tc.install)
			for _, req := range []struct{ method, path, bearer string }{
				{http.MethodGet, "/search/messages?q=invoice", f.owner},
				{http.MethodGet, "/search/messages?q=invoice&mode=fulltext", f.manager},
				{http.MethodPost, "/search/reindex", f.owner},
			} {
				res := authHTTPRequest(f.router, req.method, req.path, "", "", req.bearer)
				assertAuthStatus(t, res, http.StatusServiceUnavailable)
				if msg := assertErrorBody(t, res); msg != "service unavailable" {
					t.Fatalf("%s %s error = %q", req.method, req.path, msg)
				}
			}
			// Проверка роли выполняется до проверки подключения сервиса.
			res := authHTTPRequest(f.router, http.MethodPost, "/search/reindex", "", "", f.manager)
			assertAuthStatus(t, res, http.StatusForbidden)
		})
	}
}

func TestSearchHTTPRequiresAuthentication(t *testing.T) {
	stub := &searchServiceStub{}
	f := newSearchHTTPFixture(t, withSearch(stub))
	for _, req := range []struct{ method, path string }{
		{http.MethodGet, "/search/messages?q=invoice"},
		{http.MethodPost, "/search/reindex"},
	} {
		for _, authorization := range [][]string{nil, {"Bearer not-a-token"}} {
			res := authHTTPRequest(f.router, req.method, req.path, "", "", authorization...)
			assertAuthStatus(t, res, http.StatusUnauthorized)
			if res.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Fatalf("%s %s: missing WWW-Authenticate challenge", req.method, req.path)
			}
		}
	}
	if stub.searchCalls != 0 || stub.reindexCalls != 0 {
		t.Fatalf("unauthenticated requests reached the service: search=%d reindex=%d", stub.searchCalls, stub.reindexCalls)
	}
}

func TestReindexSearchHTTPOwnerOnly(t *testing.T) {
	stub := &searchServiceStub{reindex: domain.ReindexResult{Queued: 42}}
	f := newSearchHTTPFixture(t, withSearch(stub))

	res := authHTTPRequest(f.router, http.MethodPost, "/search/reindex", "", "", f.manager)
	assertAuthStatus(t, res, http.StatusForbidden)
	assertErrorBody(t, res)
	if stub.reindexCalls != 0 {
		t.Fatalf("manager reindex reached the service %d times", stub.reindexCalls)
	}

	res = authHTTPRequest(f.router, http.MethodPost, "/search/reindex?company_id=99", `{"ignored":true}`, "", f.owner)
	assertAuthStatus(t, res, http.StatusAccepted)
	body := decodeAuthResponse[map[string]json.RawMessage](t, res)
	if len(body) != 1 || string(body["queued"]) != "42" {
		t.Fatalf("reindex response = %s, want {\"queued\":42}", res.Body)
	}
	if stub.reindexCalls != 1 || stub.companyID != authCompanyID {
		t.Fatalf("calls=%d companyID=%d, want one call for company %d", stub.reindexCalls, stub.companyID, authCompanyID)
	}
	if !stub.hasClaims || stub.claims.Role != domain.RoleOwner {
		t.Fatalf("service context lost owner claims: %+v (present=%v)", stub.claims, stub.hasClaims)
	}
}

// Контракт RFC 09 через настоящий usecase без OpenSearch и эмбеддингов:
// валидация → 400, явные режимы и reindex → 503, reindex менеджера → 403.
func TestSearchHTTPWithUsecaseWithoutBackends(t *testing.T) {
	f := newSearchHTTPFixture(t, withSearch(usecase.NewSearchUsecase(nil, nil, nil, nil)))
	longQuery := url.Values{"q": {strings.Repeat("я", domain.MaxSearchQueryRunes+1)}}.Encode()
	for _, tc := range []struct {
		name, method, path, bearer string
		status                     int
	}{
		{"blank q", http.MethodGet, "/search/messages?q=%20%20", f.owner, http.StatusBadRequest},
		{"missing q", http.MethodGet, "/search/messages", f.manager, http.StatusBadRequest},
		{"too long q", http.MethodGet, "/search/messages?" + longQuery, f.owner, http.StatusBadRequest},
		{"unknown mode", http.MethodGet, "/search/messages?q=invoice&mode=elastic", f.owner, http.StatusBadRequest},
		{"from after to", http.MethodGet, "/search/messages?q=invoice&from=2026-12-14&to=2026-12-01", f.owner, http.StatusBadRequest},
		{"limit above max", http.MethodGet, "/search/messages?q=invoice&limit=51", f.owner, http.StatusBadRequest},
		{"fulltext disabled", http.MethodGet, "/search/messages?q=invoice&mode=fulltext", f.owner, http.StatusServiceUnavailable},
		{"vector disabled", http.MethodGet, "/search/messages?q=invoice&mode=vector", f.manager, http.StatusServiceUnavailable},
		{"hybrid disabled", http.MethodGet, "/search/messages?q=invoice&mode=hybrid", f.owner, http.StatusServiceUnavailable},
		{"reindex disabled", http.MethodPost, "/search/reindex", f.owner, http.StatusServiceUnavailable},
		{"reindex by manager", http.MethodPost, "/search/reindex", f.manager, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := authHTTPRequest(f.router, tc.method, tc.path, "", "", tc.bearer)
			assertAuthStatus(t, res, tc.status)
			assertErrorBody(t, res)
		})
	}
}
