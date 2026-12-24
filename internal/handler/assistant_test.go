package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/handler"
	"github.com/kraconst/GO_server/internal/usecase"
)

const (
	assistantPath             = "/assistant/query"
	assistantNotConfiguredMsg = "AI assistant is not configured"
)

// assistantServiceStub запоминает, что handler передал в сервис ассистента (RFC 10).
type assistantServiceStub struct {
	answer domain.AssistantAnswer
	err    error

	calls     int
	companyID int64
	query     domain.AssistantQuery
	claims    domain.AuthClaims
	hasClaims bool
	ctxErr    error
}

func (s *assistantServiceStub) Query(ctx context.Context, companyID int64, q domain.AssistantQuery) (domain.AssistantAnswer, error) {
	s.calls++
	s.companyID, s.query = companyID, q
	s.claims, s.hasClaims = domain.AuthClaimsFrom(ctx)
	s.ctxErr = ctx.Err()
	return s.answer, s.err
}

func withAssistant(service handler.AssistantService) func(*handler.Handler) {
	return func(h *handler.Handler) { h.SetAssistant(service) }
}

// newAssistantDevEnv собирает роутер без обязательной аутентификации с перехваченным логом.
func newAssistantDevEnv(service handler.AssistantService) *obsEnv {
	h := newMockHandler()
	h.SetAssistant(service)
	return newObsEnv(h)
}

func decodeAssistantJSON(t *testing.T, raw string) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		t.Fatalf("invalid JSON %s: %v", raw, err)
	}
	return value
}

func TestQueryAssistantHTTPReturnsContractAndPassesScope(t *testing.T) {
	stub := &assistantServiceStub{answer: domain.AssistantAnswer{
		Answer: "Скидку обсуждали в одном чате.",
		Chats: []domain.AssistantChatCard{{
			ID: 7, ContactName: "Иван", Status: domain.ChatStatusNegotiation, Reason: "обсуждали скидку",
			URL: "/chats?view=split&chat_id=7",
		}},
		ToolsUsed:        []string{"search_messages", "get_chat_details"},
		Degraded:         true,
		HistoryTruncated: true,
	}}
	f := newSearchHTTPFixture(t, withAssistant(stub))
	body := `{"question":"  Где обсуждали скидку?  ","company_id":99,"history":[` +
		`{"role":"user","content":"Привет"},{"role":"assistant","content":"Здравствуйте"}]}`
	wantQuery := domain.AssistantQuery{
		Question: "  Где обсуждали скидку?  ",
		History: []domain.AssistantTurn{
			{Role: domain.AssistantRoleUser, Content: "Привет"},
			{Role: domain.AssistantRoleAssistant, Content: "Здравствуйте"},
		},
	}
	want := decodeAssistantJSON(t, `{"answer":"Скидку обсуждали в одном чате.","chats":[{"id":7,"contact_name":"Иван",`+
		`"status":"negotiation","reason":"обсуждали скидку","url":"/chats?view=split&chat_id=7"}],`+
		`"tools_used":["search_messages","get_chat_details"],"degraded":true,"history_truncated":true}`)

	for i, tc := range []struct {
		role   domain.UserRole
		bearer string
	}{
		{domain.RoleOwner, f.owner},
		{domain.RoleManager, f.manager},
	} {
		t.Run(string(tc.role), func(t *testing.T) {
			// company_id из query и тела не подменяет компанию из JWT.
			res := authHTTPRequest(f.router, http.MethodPost, assistantPath+"?company_id=99", body, "", tc.bearer)
			assertAuthStatus(t, res, http.StatusOK)
			if got := decodeAssistantJSON(t, res.Body.String()); !reflect.DeepEqual(got, want) {
				t.Fatalf("response = %s, want %v", res.Body, want)
			}
			if res.Header().Get("Cache-Control") != "no-store" || res.Header().Get("X-Request-ID") == "" {
				t.Fatalf("unexpected response headers: %v", res.Header())
			}
			if stub.calls != i+1 || stub.companyID != authCompanyID {
				t.Fatalf("calls=%d companyID=%d, want call %d for company %d", stub.calls, stub.companyID, i+1, authCompanyID)
			}
			if !reflect.DeepEqual(stub.query, wantQuery) {
				t.Fatalf("service query = %+v, want %+v", stub.query, wantQuery)
			}
			if !stub.hasClaims || stub.claims.Role != tc.role || stub.claims.CompanyID != authCompanyID ||
				stub.claims.EmployeeID == nil || *stub.claims.EmployeeID != 32 {
				t.Fatalf("service context lost claims: %+v (present=%v)", stub.claims, stub.hasClaims)
			}
		})
	}
}

func TestQueryAssistantHTTPNilSlicesAreArrays(t *testing.T) {
	stub := &assistantServiceStub{answer: domain.AssistantAnswer{Answer: "Ничего не найдено."}}
	f := newSearchHTTPFixture(t, withAssistant(stub))
	for _, body := range []string{`{"question":"q"}`, `{"question":"q","history":null}`, `{"question":"q","history":[]}`} {
		res := authHTTPRequest(f.router, http.MethodPost, assistantPath, body, "", f.manager)
		assertAuthStatus(t, res, http.StatusOK)
		const want = `{"answer":"Ничего не найдено.","chats":[],"tools_used":[],"degraded":false,"history_truncated":false}`
		if res.Body.String() != want {
			t.Fatalf("response = %s, want %s", res.Body, want)
		}
		if len(stub.query.History) != 0 {
			t.Fatalf("service history = %+v, want empty", stub.query.History)
		}
	}
}

func TestQueryAssistantHTTPDevMode(t *testing.T) {
	stub := &assistantServiceStub{}
	env := newAssistantDevEnv(stub)
	for _, tc := range []struct {
		query     string
		companyID int64
	}{{"", 1}, {"?company_id=5", 5}} {
		res := env.serveBody(http.MethodPost, assistantPath+tc.query, []byte(`{"question":"q"}`), nil)
		requireStatus(t, res, http.StatusOK)
		if stub.companyID != tc.companyID || stub.hasClaims {
			t.Fatalf("%q: companyID=%d claims=%v, want company %d without claims", tc.query, stub.companyID, stub.hasClaims, tc.companyID)
		}
	}
	calls := stub.calls
	res := env.serveBody(http.MethodPost, assistantPath+"?company_id=abc", []byte(`{"question":"q"}`), nil)
	requireStatus(t, res, http.StatusBadRequest)
	if stub.calls != calls {
		t.Fatal("invalid company_id reached the service")
	}
}

func TestQueryAssistantHTTPRejectsMalformedBody(t *testing.T) {
	stub := &assistantServiceStub{}
	f := newSearchHTTPFixture(t, withAssistant(stub))
	for name, body := range map[string]string{
		"not json":         secretMarker,
		"truncated":        `{"question":"` + secretMarker,
		"trailing data":    `{"question":"q"} ` + secretMarker,
		"array":            `["` + secretMarker + `"]`,
		"question type":    `{"question":{"` + secretMarker + `":1}}`,
		"history type":     `{"question":"q","history":"` + secretMarker + `"}`,
		"history role":     `{"question":"q","history":[{"role":1,"content":"` + secretMarker + `"}]}`,
		"history elements": `{"question":"q","history":["` + secretMarker + `"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			res := authHTTPRequest(f.router, http.MethodPost, assistantPath, body, "", f.owner)
			assertAuthStatus(t, res, http.StatusBadRequest)
			if msg := assertErrorBody(t, res); msg != "invalid request body" {
				t.Fatalf("error = %q, want fixed text", msg)
			}
		})
	}
	if stub.calls != 0 {
		t.Fatalf("service called %d times for malformed bodies", stub.calls)
	}
}

func TestQueryAssistantHTTPRejectsOversizedBody(t *testing.T) {
	stub := &assistantServiceStub{}
	f := newSearchHTTPFixture(t, withAssistant(stub))
	body := `{"question":"` + strings.Repeat("a", 1<<20) + `"}`
	res := authHTTPRequest(f.router, http.MethodPost, assistantPath, body, "", f.owner)
	assertAuthStatus(t, res, http.StatusRequestEntityTooLarge)
	if msg := assertErrorBody(t, res); msg != "request body too large" || stub.calls != 0 {
		t.Fatalf("error = %q, service calls = %d", msg, stub.calls)
	}
}

func TestQueryAssistantHTTPRequiresAuthentication(t *testing.T) {
	stub := &assistantServiceStub{}
	f := newSearchHTTPFixture(t, withAssistant(stub))
	for _, authorization := range [][]string{nil, {"Bearer not-a-token"}} {
		res := authHTTPRequest(f.router, http.MethodPost, assistantPath, `{"question":"q"}`, "", authorization...)
		assertAuthStatus(t, res, http.StatusUnauthorized)
		if res.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Fatal("missing WWW-Authenticate challenge")
		}
	}
	if stub.calls != 0 {
		t.Fatalf("unauthenticated requests reached the service %d times", stub.calls)
	}
}

func TestQueryAssistantHTTPMapsServiceErrors(t *testing.T) {
	validationErr := fmt.Errorf("%w: question must contain 1 to 2000 characters", domain.ErrValidation)
	for _, tc := range []struct {
		name   string
		err    error
		status int
		msg    string
	}{
		{"validation", validationErr, http.StatusBadRequest, validationErr.Error()},
		{"forbidden", domain.ErrForbidden, http.StatusForbidden, domain.ErrForbidden.Error()},
		{"unavailable", fmt.Errorf("%w: key %s", domain.ErrUnavailable, secretMarker), http.StatusServiceUnavailable, assistantNotConfiguredMsg},
		{"bad gateway", fmt.Errorf("%w: provider replied %s", domain.ErrBadGateway, secretMarker), http.StatusBadGateway, "AI provider request failed"},
		{"deadline", fmt.Errorf("assistant: %w: %s", context.DeadlineExceeded, secretMarker), http.StatusGatewayTimeout, "AI assistant did not respond in time"},
		{"deadline with unavailable", errors.Join(domain.ErrUnavailable, context.DeadlineExceeded), http.StatusGatewayTimeout, "AI assistant did not respond in time"},
		{"unexpected", errors.New("assistant failed: " + secretMarker), http.StatusInternalServerError, "internal server error"},
		// Отмена внутри сервера: клиент ещё ждёт ответа, поэтому это ошибка сервера, а не 499.
		{"canceled with live client", fmt.Errorf("%w: %s", context.Canceled, secretMarker), http.StatusInternalServerError, "internal server error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &assistantServiceStub{err: tc.err}
			env := newAssistantDevEnv(stub)
			res := env.serveBody(http.MethodPost, assistantPath, []byte(`{"question":"q"}`), nil)
			requireStatus(t, res, tc.status)
			if msg := assertErrorBody(t, res); msg != tc.msg || strings.Contains(res.Body.String(), secretMarker) {
				t.Fatalf("error body = %s, want %q without internal details", res.Body, tc.msg)
			}
			if stub.calls != 1 {
				t.Fatalf("service calls = %d, want 1", stub.calls)
			}
			if tc.status >= http.StatusInternalServerError {
				requireLogField(t, env.findLogRecord(t, "http request"), "error", tc.err.Error())
			}
		})
	}
}

func TestQueryAssistantHTTPClientCancellationIsNotServerError(t *testing.T) {
	stub := &assistantServiceStub{err: fmt.Errorf("assistant: request interrupted: %w", context.Canceled)}
	env := newAssistantDevEnv(stub)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodPost, assistantPath, strings.NewReader(`{"question":"q"}`)).WithContext(ctx)
	res := httptest.NewRecorder()
	env.router.ServeHTTP(res, req)

	if !errors.Is(stub.ctxErr, context.Canceled) {
		t.Fatalf("service context error = %v, want request cancellation", stub.ctxErr)
	}
	if res.Code != 499 || res.Body.Len() != 0 {
		t.Fatalf("status = %d body = %q, want 499 without body", res.Code, res.Body)
	}
	record := env.findLogRecord(t, "http request")
	requireLogField(t, record, "level", "WARN")
	requireLogField(t, record, "error", stub.err.Error())
	metrics := metricsBody(t, env)
	if !strings.Contains(metrics, `telecorp_http_requests_total{method="POST",route="/assistant/query",status="499"} 1`) ||
		strings.Contains(metrics, `status_class="5xx"`) {
		t.Fatalf("cancellation is counted incorrectly:\n%s", metrics)
	}
}

func TestQueryAssistantHTTPWithoutServiceReturns503(t *testing.T) {
	for _, tc := range []struct {
		name    string
		install func(*handler.Handler)
	}{
		{"never installed", nil},
		{"nil interface", withAssistant(nil)},
		{"typed nil stub", withAssistant((*assistantServiceStub)(nil))},
		{"typed nil usecase", withAssistant((*usecase.AssistantUsecase)(nil))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSearchHTTPFixture(t, tc.install)
			for _, bearer := range []string{f.owner, f.manager} {
				res := authHTTPRequest(f.router, http.MethodPost, assistantPath, `{"question":"q"}`, "", bearer)
				assertAuthStatus(t, res, http.StatusServiceUnavailable)
				if msg := assertErrorBody(t, res); msg != assistantNotConfiguredMsg {
					t.Fatalf("error = %q, want %q", msg, assistantNotConfiguredMsg)
				}
			}
		})
	}
}

// Контракт RFC 10 через настоящий usecase без AI: валидация → 400, корректный вопрос → 503.
func TestQueryAssistantHTTPWithUsecaseWithoutAI(t *testing.T) {
	f := newSearchHTTPFixture(t, withAssistant(usecase.NewAssistantUsecase(nil, nil, usecase.AssistantOptions{})))
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"empty body", "", http.StatusBadRequest},
		{"null body", "null", http.StatusBadRequest},
		{"no question", `{}`, http.StatusBadRequest},
		{"blank question", `{"question":" \n "}`, http.StatusBadRequest},
		{"long question", `{"question":"` + strings.Repeat("я", 2001) + `"}`, http.StatusBadRequest},
		{"system role", `{"question":"q","history":[{"role":"system","content":"x"}]}`, http.StatusBadRequest},
		{"tool role", `{"question":"q","history":[{"role":"tool","content":"x"}]}`, http.StatusBadRequest},
		{"no role", `{"question":"q","history":[{"content":"x"}]}`, http.StatusBadRequest},
		{"longest question", `{"question":"` + strings.Repeat("я", 2000) + `"}`, http.StatusServiceUnavailable},
		{"valid history", `{"question":"q","history":[{"role":"user","content":"x"}]}`, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := authHTTPRequest(f.router, http.MethodPost, assistantPath, tc.body, "", f.manager)
			assertAuthStatus(t, res, tc.status)
			msg := assertErrorBody(t, res)
			if tc.status == http.StatusServiceUnavailable && msg != assistantNotConfiguredMsg {
				t.Fatalf("error = %q, want %q", msg, assistantNotConfiguredMsg)
			}
		})
	}
}
