package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/handler"
	"github.com/kraconst/GO_server/internal/requestid"
	"github.com/kraconst/GO_server/internal/usecase"
)

const (
	connectTestCode     = "54321"
	connectTestPassword = "cloud-secret-pass"
)

// The composition root installs the real usecase through this interface.
var _ handler.AccountConnectService = (*usecase.AccountConnectUsecase)(nil)

type fakeAccountConnect struct {
	calls     int
	method    string
	companyID int64
	accountID int64
	mode      domain.ConnectMode
	code      string
	password  string
	requestID string
	state     domain.ConnectState
	result    usecase.DisconnectResult
	err       error
}

func (f *fakeAccountConnect) record(method string, companyID, accountID int64) {
	f.calls++
	f.method, f.companyID, f.accountID = method, companyID, accountID
}

func (f *fakeAccountConnect) Start(ctx context.Context, companyID, accountID int64, mode domain.ConnectMode) (domain.ConnectState, error) {
	f.record("connect", companyID, accountID)
	f.mode = mode
	f.requestID = requestid.FromContext(ctx)
	return f.state, f.err
}

func (f *fakeAccountConnect) Status(_ context.Context, companyID, accountID int64) (domain.ConnectState, error) {
	f.record("status", companyID, accountID)
	return f.state, f.err
}

func (f *fakeAccountConnect) Confirm(_ context.Context, companyID, accountID int64, code, password string) (domain.ConnectState, error) {
	f.record("confirm", companyID, accountID)
	f.code, f.password = code, password
	return f.state, f.err
}

func (f *fakeAccountConnect) Cancel(_ context.Context, companyID, accountID int64) error {
	f.record("cancel", companyID, accountID)
	return f.err
}

func (f *fakeAccountConnect) Disconnect(_ context.Context, companyID, accountID int64) (usecase.DisconnectResult, error) {
	f.record("disconnect", companyID, accountID)
	return f.result, f.err
}

type connectTestEnv struct {
	router  *gin.Engine
	owner   string
	manager string
	logs    *bytes.Buffer
}

// newConnectTestEnv builds the real router with JWT auth; service == nil leaves
// the connect service uninstalled.
func newConnectTestEnv(t *testing.T, service *fakeAccountConnect) connectTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	authRepo := authTestUsers(t)
	jwt, err := usecase.NewJWT(authTestSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	h := handler.New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetLogger(slog.New(slog.NewJSONHandler(logs, nil)))
	h.SetAuth(usecase.NewAuthUsecase(authRepo, httpAuthCompanyRepo{auth: authRepo}, jwt), false, nil)
	if service != nil {
		h.SetAccountConnect(service)
	}
	router := h.InitRoutes()
	return connectTestEnv{
		router:  router,
		owner:   "Bearer " + authTestLogin(t, router, authRepo.owner.Email),
		manager: "Bearer " + authTestLogin(t, router, authRepo.manager.Email),
		logs:    logs,
	}
}

type connectRoute struct {
	name    string
	method  string
	suffix  string
	noStore bool
}

var connectRoutes = []connectRoute{
	{"connect", http.MethodPost, "/connect", true},
	{"status", http.MethodGet, "/connect/status", true},
	{"confirm", http.MethodPost, "/confirm", true},
	{"cancel", http.MethodPost, "/connect/cancel", true},
	{"disconnect", http.MethodPost, "/disconnect", false},
}

func connectPath(id string, route connectRoute) string {
	return "/accounts/" + id + route.suffix
}

func assertNoStore(t *testing.T, route connectRoute, res *httptest.ResponseRecorder) {
	t.Helper()
	if route.noStore && res.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s: Cache-Control = %q, want no-store (status %d)", route.name, res.Header().Get("Cache-Control"), res.Code)
	}
}

// assertFlatError requires exactly {"error": want}.
func assertFlatError(t *testing.T, res *httptest.ResponseRecorder, want string) {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid JSON body %q: %v", res.Body.String(), err)
	}
	if len(body) != 1 || body["error"] != want {
		t.Fatalf("body = %s, want {\"error\":%q}", res.Body.String(), want)
	}
}

func TestAccountConnectEndpointsSuccess(t *testing.T) {
	expires := time.Date(2026, 12, 1, 10, 0, 30, 0, time.UTC)
	waiting := domain.ConnectState{State: domain.ConnectStateWaitingQR, QRURL: "tg://login?token=AQID", ExpiresAt: &expires}
	for _, tc := range []struct {
		route  connectRoute
		body   string
		state  domain.ConnectState
		result usecase.DisconnectResult
		want   string
	}{
		{connectRoutes[0], "", waiting, usecase.DisconnectResult{}, `{"state":"waiting_qr","qr_url":"tg://login?token=AQID","expires_at":"2026-12-01T10:00:30Z"}`},
		{connectRoutes[1], "", domain.ConnectState{State: domain.ConnectStateIdle}, usecase.DisconnectResult{}, `{"state":"idle"}`},
		{connectRoutes[2], `{"code":"` + connectTestCode + `"}`, domain.ConnectState{State: domain.ConnectState2FARequired}, usecase.DisconnectResult{}, `{"state":"2fa_required"}`},
		{connectRoutes[3], "", domain.ConnectState{}, usecase.DisconnectResult{}, `{"status":"canceled"}`},
		{connectRoutes[4], "", domain.ConnectState{}, usecase.DisconnectResult{Status: "disconnected", TelegramLogout: usecase.TelegramLogoutDone}, `{"status":"disconnected","telegram_logout":"done"}`},
	} {
		t.Run(tc.route.name, func(t *testing.T) {
			service := &fakeAccountConnect{state: tc.state, result: tc.result}
			env := newConnectTestEnv(t, service)
			res := authHTTPRequest(env.router, tc.route.method, connectPath("9", tc.route), tc.body, "", env.owner)
			if res.Code != http.StatusOK || res.Body.String() != tc.want {
				t.Fatalf("status=%d body=%s, want 200 %s", res.Code, res.Body, tc.want)
			}
			if service.calls != 1 || service.method != tc.route.name || service.companyID != authCompanyID || service.accountID != 9 {
				t.Fatalf("service call = %+v, want one %s for company %d account 9", service, tc.route.name, authCompanyID)
			}
			assertNoStore(t, tc.route, res)
		})
	}
}

func TestAccountConnectStartMode(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       domain.ConnectMode
	}{
		{"empty body defaults to qr", "", domain.ConnectModeQR},
		{"empty object defaults to qr", "{}", domain.ConnectModeQR},
		{"null body defaults to qr", "null", domain.ConnectModeQR},
		{"empty mode defaults to qr", `{"mode":""}`, domain.ConnectModeQR},
		{"explicit qr", `{"mode":"qr"}`, domain.ConnectModeQR},
		{"phone", `{"mode":"phone"}`, domain.ConnectModePhone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &fakeAccountConnect{state: domain.ConnectState{State: domain.ConnectStateCodeRequired}}
			env := newConnectTestEnv(t, service)
			res := authHTTPRequest(env.router, http.MethodPost, "/accounts/9/connect", tc.body, "", env.owner)
			if res.Code != http.StatusOK || service.calls != 1 || service.mode != tc.want {
				t.Fatalf("status=%d calls=%d mode=%q, want 200 with mode %q", res.Code, service.calls, service.mode, tc.want)
			}
		})
	}
}

func TestAccountConnectConfirmPassesInputsWithoutLogging(t *testing.T) {
	service := &fakeAccountConnect{state: domain.ConnectState{State: domain.ConnectStateActive}}
	env := newConnectTestEnv(t, service)
	body := `{"code":" ` + connectTestCode + ` ","password":"` + connectTestPassword + `"}`
	res := authHTTPRequest(env.router, http.MethodPost, "/accounts/9/confirm", body, "", env.owner)
	if res.Code != http.StatusOK || res.Body.String() != `{"state":"active"}` {
		t.Fatalf("status=%d body=%s", res.Code, res.Body)
	}
	if service.code != " "+connectTestCode+" " || service.password != connectTestPassword {
		t.Fatalf("confirm inputs were not passed through to the usecase")
	}
	if strings.Contains(env.logs.String(), connectTestCode) || strings.Contains(env.logs.String(), connectTestPassword) {
		t.Fatal("confirm code or password leaked into logs")
	}
	if strings.Contains(res.Body.String(), connectTestPassword) {
		t.Fatal("confirm password leaked into the response")
	}
}

func TestAccountConnectBadRequests(t *testing.T) {
	for _, route := range connectRoutes {
		for _, id := range []string{"0", "-1", "abc"} {
			t.Run(route.name+" id "+id, func(t *testing.T) {
				service := &fakeAccountConnect{}
				env := newConnectTestEnv(t, service)
				res := authHTTPRequest(env.router, route.method, connectPath(id, route), "", "", env.owner)
				if res.Code != http.StatusBadRequest || service.calls != 0 {
					t.Fatalf("status=%d calls=%d, want 400 without service call", res.Code, service.calls)
				}
				assertFlatError(t, res, "invalid account id")
				assertNoStore(t, route, res)
			})
		}
	}

	for _, tc := range []struct {
		name, path, body, want string
	}{
		{"unknown mode", "/accounts/9/connect", `{"mode":"sms"}`, "mode must be qr or phone"},
		{"mode case", "/accounts/9/connect", `{"mode":"QR"}`, "mode must be qr or phone"},
		{"mode type", "/accounts/9/connect", `{"mode":1}`, "invalid request body"},
		{"malformed connect", "/accounts/9/connect", `{"mode":`, "invalid request body"},
		{"connect array", "/accounts/9/connect", `[]`, "invalid request body"},
		{"connect trailing data", "/accounts/9/connect", `{"mode":"qr"} {}`, "invalid request body"},
		{"malformed confirm", "/accounts/9/confirm", `{"code":"` + connectTestCode, "invalid request body"},
		{"confirm code type", "/accounts/9/confirm", `{"code":54321}`, "invalid request body"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &fakeAccountConnect{}
			env := newConnectTestEnv(t, service)
			res := authHTTPRequest(env.router, http.MethodPost, tc.path, tc.body, "", env.owner)
			if res.Code != http.StatusBadRequest || service.calls != 0 {
				t.Fatalf("status=%d calls=%d, want 400 without service call", res.Code, service.calls)
			}
			assertFlatError(t, res, tc.want)
			if res.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("400 response lost Cache-Control: no-store")
			}
			if strings.Contains(res.Body.String(), connectTestCode) || strings.Contains(env.logs.String(), connectTestCode) {
				t.Fatal("malformed confirm body was echoed")
			}
		})
	}
}

func TestAccountConnectManagerForbidden(t *testing.T) {
	for _, route := range connectRoutes {
		t.Run(route.name, func(t *testing.T) {
			service := &fakeAccountConnect{}
			env := newConnectTestEnv(t, service)
			res := authHTTPRequest(env.router, route.method, connectPath("9", route), "", "", env.manager)
			if res.Code != http.StatusForbidden || service.calls != 0 {
				t.Fatalf("status=%d calls=%d, want 403 without service call", res.Code, service.calls)
			}
			assertFlatError(t, res, domain.ErrForbidden.Error())
			assertNoStore(t, route, res)
		})
	}
}

func TestAccountConnectErrorMapping(t *testing.T) {
	wrapped := func(err error) error { return fmt.Errorf("connector: %w", err) }
	cases := []struct {
		name   string
		routes []string
		err    error
		status int
		want   string
	}{
		{"not found", []string{"connect", "status", "confirm", "cancel", "disconnect"}, fmt.Errorf("%w: account not found", domain.ErrNotFound), http.StatusNotFound, "account not found"},
		{"forbidden", []string{"connect", "status", "confirm", "cancel", "disconnect"}, domain.ErrForbidden, http.StatusForbidden, domain.ErrForbidden.Error()},
		{"internal", []string{"connect", "status", "confirm", "cancel", "disconnect"}, errors.New("private details"), http.StatusInternalServerError, "internal server error"},
		{"already connected", []string{"connect"}, usecase.ErrAccountAlreadyConnected, http.StatusConflict, "account already connected; disconnect first"},
		{"no pending step", []string{"confirm"}, usecase.ErrConnectNoPendingStep, http.StatusConflict, "no connect step awaits input"},
		{"sync running", []string{"disconnect"}, usecase.ErrAccountSyncRunning, http.StatusConflict, "account sync is running"},
		{"telegram unavailable", []string{"connect", "status", "confirm", "cancel"}, usecase.ErrTelegramUnavailable, http.StatusServiceUnavailable, "Telegram is not configured"},
		{"attempts limit", []string{"connect"}, wrapped(usecase.ErrConnectAttemptsLimit), http.StatusServiceUnavailable, "too many connect attempts in progress"},
		{"start timeout", []string{"connect"}, wrapped(context.DeadlineExceeded), http.StatusGatewayTimeout, "Telegram did not respond in time"},
		{"step timeout", []string{"confirm"}, wrapped(context.DeadlineExceeded), http.StatusGatewayTimeout, "Telegram did not respond in time"},
		{"invalid code", []string{"confirm"}, wrapped(usecase.ErrConnectInvalidCode), http.StatusBadRequest, "invalid code"},
		{"invalid password", []string{"confirm"}, wrapped(usecase.ErrConnectInvalidPassword), http.StatusBadRequest, "invalid password"},
		{"code required", []string{"confirm"}, usecase.ErrConnectCodeRequired, http.StatusBadRequest, "code is required"},
		{"password required", []string{"confirm"}, usecase.ErrConnectPasswordRequired, http.StatusBadRequest, "password is required"},
	}
	byName := make(map[string]connectRoute, len(connectRoutes))
	for _, route := range connectRoutes {
		byName[route.name] = route
	}
	for _, tc := range cases {
		for _, name := range tc.routes {
			route := byName[name]
			t.Run(tc.name+" "+name, func(t *testing.T) {
				service := &fakeAccountConnect{err: tc.err}
				env := newConnectTestEnv(t, service)
				res := authHTTPRequest(env.router, route.method, connectPath("9", route), "", "", env.owner)
				if res.Code != tc.status || service.calls != 1 {
					t.Fatalf("status=%d calls=%d, want %d after one service call", res.Code, service.calls, tc.status)
				}
				assertFlatError(t, res, tc.want)
				assertNoStore(t, route, res)
			})
		}
	}
}

func TestAccountConnectWithoutService(t *testing.T) {
	for _, route := range connectRoutes {
		t.Run(route.name, func(t *testing.T) {
			env := newConnectTestEnv(t, nil)
			res := authHTTPRequest(env.router, route.method, connectPath("9", route), "", "", env.owner)
			if route.name == "disconnect" {
				if res.Code != http.StatusInternalServerError {
					t.Fatalf("status=%d, want 500", res.Code)
				}
				assertFlatError(t, res, "internal server error")
				return
			}
			if res.Code != http.StatusServiceUnavailable {
				t.Fatalf("status=%d, want 503", res.Code)
			}
			assertFlatError(t, res, "Telegram is not configured")
			assertNoStore(t, route, res)
		})
	}
}

func TestAccountDisconnectFailedLogoutIsPartialSuccess(t *testing.T) {
	service := &fakeAccountConnect{result: usecase.DisconnectResult{
		Status:         usecase.DisconnectStatusDisconnected,
		TelegramLogout: usecase.TelegramLogoutFailed,
		LogoutError:    errors.New("rpc error: AUTH_KEY_UNREGISTERED"),
	}}
	env := newConnectTestEnv(t, service)
	res := authHTTPRequest(env.router, http.MethodPost, "/accounts/9/disconnect", "", "", env.owner)
	if res.Code != http.StatusOK || res.Body.String() != `{"status":"disconnected","telegram_logout":"failed"}` {
		t.Fatalf("status=%d body=%s, want 200 with telegram_logout failed", res.Code, res.Body)
	}
	logs := env.logs.String()
	if !strings.Contains(logs, "telegram logout failed on disconnect") || !strings.Contains(logs, "telegram_logout_failed") {
		t.Fatalf("logout failure was not logged: %s", logs)
	}
	if strings.Contains(logs, "AUTH_KEY_UNREGISTERED") {
		t.Fatal("logout log contains provider error text")
	}
}

func TestAccountConnectTimeoutLogsRequestID(t *testing.T) {
	const id = "telegram-start-42"
	service := &fakeAccountConnect{err: fmt.Errorf("provider-detail-marker: %w", context.DeadlineExceeded)}
	env := newConnectTestEnv(t, service)
	req := httptest.NewRequest(http.MethodPost, "/accounts/9/connect", nil)
	req.Header.Set("Authorization", env.owner)
	req.Header.Set(handler.RequestIDHeader, id)
	res := httptest.NewRecorder()
	env.router.ServeHTTP(res, req)
	if res.Code != http.StatusGatewayTimeout || res.Header().Get(handler.RequestIDHeader) != id || service.requestID != id {
		t.Fatalf("status=%d header=%q context request ID=%q", res.Code, res.Header().Get(handler.RequestIDHeader), service.requestID)
	}
	assertFlatError(t, res, "Telegram did not respond in time")
	logs := env.logs.String()
	if !strings.Contains(logs, `"request_id":"`+id+`"`) || !strings.Contains(logs, `"status":504`) || strings.Contains(logs, "provider-detail-marker") {
		t.Fatalf("unexpected timeout log: %s", logs)
	}
}

func TestAccountDisconnectSkippedLogout(t *testing.T) {
	service := &fakeAccountConnect{result: usecase.DisconnectResult{
		Status: usecase.DisconnectStatusDisconnected, TelegramLogout: usecase.TelegramLogoutSkipped,
	}}
	env := newConnectTestEnv(t, service)
	res := authHTTPRequest(env.router, http.MethodPost, "/accounts/9/disconnect", "", "", env.owner)
	if res.Code != http.StatusOK || res.Body.String() != `{"status":"disconnected","telegram_logout":"skipped"}` {
		t.Fatalf("status=%d body=%s", res.Code, res.Body)
	}
	if strings.Contains(env.logs.String(), "telegram logout failed") {
		t.Fatal("skipped logout must not be logged as a failure")
	}
}

func TestAccountConnectDevSessionScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service := &fakeAccountConnect{state: domain.ConnectState{State: domain.ConnectStateIdle}}
	h := handler.New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetAccountConnect(service)
	router := h.InitRoutes()

	res := authHTTPRequest(router, http.MethodGet, "/accounts/9/connect/status?company_id=3", "", "")
	if res.Code != http.StatusOK || service.companyID != 3 || service.accountID != 9 {
		t.Fatalf("status=%d scope=(%d,%d), want 200 for (3,9)", res.Code, service.companyID, service.accountID)
	}
	res = authHTTPRequest(router, http.MethodGet, "/accounts/9/connect/status?company_id=0", "", "")
	if res.Code != http.StatusBadRequest || service.calls != 1 {
		t.Fatalf("status=%d calls=%d, want 400 for invalid company_id", res.Code, service.calls)
	}
	if res.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("dev-session error lost Cache-Control: no-store")
	}
}
