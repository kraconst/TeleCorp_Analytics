package handler_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/handler"
	"github.com/kraconst/GO_server/internal/usecase"
)

type emailVerificationHTTPStub struct {
	err          error
	registration usecase.RegisterInput
	challenge    usecase.EmailVerification
	token        string
	code         string
	email        string
	password     string
	companyID    int64
	employeeID   int64
}

func (s *emailVerificationHTTPStub) StartRegistration(_ context.Context, input usecase.RegisterInput) (usecase.EmailVerification, error) {
	s.registration = input
	return s.challenge, s.err
}

func (s *emailVerificationHTTPStub) ResendRegistration(_ context.Context, token, email string) (usecase.EmailVerification, error) {
	s.token, s.email = token, email
	return s.challenge, s.err
}

func (s *emailVerificationHTTPStub) ConfirmRegistration(_ context.Context, token, code string) (usecase.Registration, error) {
	s.token, s.code = token, code
	return usecase.Registration{
		AuthSession: usecase.AuthSession{Token: "confirmed-owner-session", User: domain.User{Role: domain.RoleOwner}},
		Company:     domain.Company{ID: authCompanyID},
	}, s.err
}

func (s *emailVerificationHTTPStub) IssueInvitation(_ context.Context, companyID, employeeID int64, email string) error {
	s.companyID, s.employeeID, s.email = companyID, employeeID, email
	return s.err
}

func (s *emailVerificationHTTPStub) AcceptInvitation(_ context.Context, token, password string) (usecase.AuthSession, error) {
	s.token, s.password = token, password
	return usecase.AuthSession{Token: "confirmed-manager-session", User: domain.User{Role: domain.RoleManager}}, s.err
}

func newProofHTTPHandler(t *testing.T, required bool, logger io.Writer) (*handler.Handler, *httpAuthRepo) {
	t.Helper()
	repo := authTestUsers(t)
	jwt, err := usecase.NewJWT(authTestSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h := handler.New(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h.SetLogger(slog.New(slog.NewTextHandler(logger, nil)))
	h.SetAuth(usecase.NewAuthUsecase(repo, httpAuthCompanyRepo{auth: repo}, jwt), required, []string{authTestOrigin})
	return h, repo
}

func TestEmailVerificationHTTPRegistration(t *testing.T) {
	h, _ := newProofHTTPHandler(t, true, io.Discard)
	stub := &emailVerificationHTTPStub{challenge: usecase.EmailVerification{
		VerificationToken: "browser-proof", MaskedEmail: "n***@example.test",
		ExpiresAt: time.Now().Add(10 * time.Minute), ResendAt: time.Now().Add(time.Minute),
	}}
	h.SetEmailVerification(stub)
	router := h.InitRoutes()
	initial := authHTTPRequest(router, http.MethodPost, "/auth/register", `{
		"company_name":"Test Company", "owner_name":"Owner", "email":"new-owner@example.test",
		"password":"`+authTestPassword+`", "timezone":"UTC"
	}`, "")
	assertAuthStatus(t, initial, http.StatusAccepted)
	assertAuthResponseHidesPassword(t, initial)
	challenge := decodeAuthResponse[usecase.EmailVerification](t, initial)
	if challenge.VerificationToken != stub.challenge.VerificationToken || challenge.MaskedEmail != stub.challenge.MaskedEmail ||
		!challenge.ExpiresAt.Equal(stub.challenge.ExpiresAt) || !challenge.ResendAt.Equal(stub.challenge.ResendAt) ||
		strings.Contains(initial.Body.String(), `"token"`) || strings.Contains(initial.Body.String(), "new-owner@example.test") ||
		initial.Header().Get("Cache-Control") != "no-store" || stub.registration.Email != "new-owner@example.test" || stub.registration.Company.Timezone != "UTC" {
		t.Fatal("registration response or forwarded input is invalid")
	}
	stub.challenge.MaskedEmail = "r***@example.test"
	resend := authHTTPRequest(router, http.MethodPost, "/auth/register/resend", `{
		"verification_token":"browser-proof", "email":"replacement@example.test"
	}`, "")
	assertAuthStatus(t, resend, http.StatusAccepted)
	if response := decodeAuthResponse[usecase.EmailVerification](t, resend); response.MaskedEmail != stub.challenge.MaskedEmail ||
		stub.token != "browser-proof" || stub.email != "replacement@example.test" || resend.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("replacement challenge did not preserve the session or cache policy")
	}
	confirm := authHTTPRequest(router, http.MethodPost, "/auth/register/confirm", `{"verification_token":"browser-proof","code":"012345"}`, "")
	assertAuthStatus(t, confirm, http.StatusCreated)
	if response := decodeAuthResponse[httpAuthResponse](t, confirm); response.Token != "confirmed-owner-session" || response.User.Role != domain.RoleOwner ||
		response.Company.ID != authCompanyID || confirm.Header().Get("Cache-Control") != "no-store" || stub.code != "012345" {
		t.Fatal("confirmed registration did not issue the owner session")
	}
	assertAuthStatus(t, authHTTPRequest(router, http.MethodGet, "/auth/register/confirm", "", ""), http.StatusUnauthorized)
	assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, "/auth/register/confirm/", `{}`, ""), http.StatusUnauthorized)
}

func TestEmailVerificationHTTPInvitesRequireOwner(t *testing.T) {
	h, repo := newProofHTTPHandler(t, true, io.Discard)
	stub := &emailVerificationHTTPStub{}
	h.SetEmailVerification(stub)
	router := h.InitRoutes()
	owner := authTestLogin(t, router, repo.owner.Email)
	manager := authTestLogin(t, router, repo.manager.Email)
	const invite = `{"email":"employee@example.test","employee_id":11,"company_id":999}`
	assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, "/users/invite", invite, ""), http.StatusUnauthorized)
	assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, "/users/invite", invite, "", "Bearer "+manager), http.StatusForbidden)
	response := authHTTPRequest(router, http.MethodPost, "/users/invite?company_id=998", invite, "", "Bearer "+owner)
	assertAuthStatus(t, response, http.StatusAccepted)
	if body := decodeAuthResponse[map[string]bool](t, response); !body["sent"] || stub.companyID != authCompanyID ||
		stub.employeeID != 11 || stub.email != "employee@example.test" || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("owner invitation did not retain JWT company scope")
	}
	assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, "/users", invite, "", "Bearer "+owner), http.StatusForbidden)
	accept := authHTTPRequest(router, http.MethodPost, "/auth/invite/accept", `{"token":"employee-invite","password":"`+authTestPassword+`"}`, "")
	assertAuthStatus(t, accept, http.StatusOK)
	assertAuthResponseHidesPassword(t, accept)
	if session := decodeAuthResponse[httpAuthResponse](t, accept); session.Token != "confirmed-manager-session" || session.User.Role != domain.RoleManager ||
		stub.token != "employee-invite" || stub.password != authTestPassword || accept.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("invitation acceptance lost session, credentials forwarding, or cache policy")
	}
}

func TestEmailVerificationHTTPErrorsAreSanitized(t *testing.T) {
	var accessLog bytes.Buffer
	h, _ := newProofHTTPHandler(t, true, &accessLog)
	stub := &emailVerificationHTTPStub{}
	h.SetEmailVerification(stub)
	router := h.InitRoutes()
	for _, tc := range []struct {
		path   string
		err    error
		status int
	}{
		{"/auth/register", domain.ErrUnavailable, http.StatusServiceUnavailable},
		{"/auth/register/resend", domain.ErrEmailRateLimited, http.StatusTooManyRequests},
		{"/auth/register/confirm", domain.ErrEmailChallengeInvalid, http.StatusBadRequest},
		{"/auth/invite/accept", domain.ErrConflict, http.StatusConflict},
		{"/auth/invite/accept", errors.New("backend failure"), http.StatusInternalServerError},
	} {
		stub.err = fmt.Errorf("raw-provider-private@example.test 987654: %w", tc.err)
		response := authHTTPRequest(router, http.MethodPost, tc.path, `{}`, "")
		assertAuthStatus(t, response, tc.status)
		if response.Header().Get("Cache-Control") != "no-store" || strings.Contains(response.Body.String(), "raw-provider-private") ||
			strings.Contains(response.Body.String(), "987654") {
			t.Fatalf("response for %s exposed private data or lost cache policy", tc.path)
		}
		assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, tc.path, `{"password":`, ""), http.StatusBadRequest)
	}
	if strings.Contains(accessLog.String(), "raw-provider-private") || strings.Contains(accessLog.String(), "987654") {
		t.Fatal("access logging exposed raw verification errors")
	}
	legacy, _ := newProofHTTPHandler(t, true, io.Discard)
	for _, path := range []string{"/auth/register/resend", "/auth/register/confirm", "/auth/invite/accept"} {
		assertAuthStatus(t, authHTTPRequest(legacy.InitRoutes(), http.MethodPost, path, `{}`, ""), http.StatusServiceUnavailable)
	}
}
