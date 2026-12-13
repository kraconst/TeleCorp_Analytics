package handler_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/handler"
	"github.com/kraconst/GO_server/internal/usecase"
	"golang.org/x/crypto/bcrypt"
)

const (
	authTestSecret   = "test-only-signing-key-with-32-bytes"
	authTestPassword = "local-test-password"
	authTestOrigin   = "https://app.example.test"
	authCompanyID    = 31
)

type httpAuthRepo struct {
	company          domain.Company
	owner            domain.User
	manager          domain.User
	registered       domain.Employee
	invite           domain.User
	registerErr      error
	inviteErr        error
	meCompanyID      int64
	meUserID         int64
	managerInactive  bool
	managerAccessErr error
}

func (r *httpAuthRepo) Register(_ context.Context, company domain.Company, employee domain.Employee, owner domain.User) (domain.Company, domain.User, error) {
	if r.registerErr != nil {
		return domain.Company{}, domain.User{}, r.registerErr
	}
	company.ID = authCompanyID
	employee.ID, employee.CompanyID = 32, company.ID
	owner.ID, owner.CompanyID, owner.EmployeeID = 33, company.ID, &employee.ID
	r.company, r.registered, r.owner = company, employee, owner
	return company, owner, nil
}

func (r *httpAuthRepo) GetByEmail(_ context.Context, email string) (*domain.User, error) {
	for _, user := range []domain.User{r.owner, r.manager} {
		if user.ID != 0 && email == user.Email {
			return &user, nil
		}
	}
	return nil, domain.ErrNotFound
}

func (r *httpAuthRepo) GetByCompanyAndID(_ context.Context, companyID, userID int64) (*domain.User, error) {
	r.meCompanyID, r.meUserID = companyID, userID
	for _, user := range []domain.User{r.owner, r.manager} {
		if user.ID != 0 && user.ID == userID && user.CompanyID == companyID {
			return &user, nil
		}
	}
	return nil, domain.ErrNotFound
}

func (r *httpAuthRepo) HasActiveManager(_ context.Context, companyID, userID, employeeID int64) (bool, error) {
	if r.managerAccessErr != nil {
		return false, r.managerAccessErr
	}
	return !r.managerInactive && r.manager.ID == userID && r.manager.CompanyID == companyID &&
		r.manager.EmployeeID != nil && *r.manager.EmployeeID == employeeID, nil
}

func (r *httpAuthRepo) InviteManager(_ context.Context, user domain.User) (domain.User, error) {
	if r.inviteErr != nil {
		return domain.User{}, r.inviteErr
	}
	user.ID = 34
	r.invite = user
	return user, nil
}

type httpAuthCompanyRepo struct {
	usecase.CompanyRepository
	auth *httpAuthRepo
}

func (r httpAuthCompanyRepo) GetByID(_ context.Context, id int64) (*domain.Company, error) {
	if r.auth.company.ID != id {
		return nil, domain.ErrNotFound
	}
	company := r.auth.company
	return &company, nil
}

type httpLegacyUserRepo struct {
	usecase.UserRepository
	created domain.User
}

func (r *httpLegacyUserRepo) Create(_ context.Context, user domain.User) (int64, error) {
	r.created = user
	return 35, nil
}

func newHTTPAuthRouter(t *testing.T, repo *httpAuthRepo, legacy *httpLegacyUserRepo, required, configured bool) *gin.Engine {
	t.Helper()
	var auth *usecase.AuthUsecase
	if configured {
		jwt, err := usecase.NewJWT(authTestSecret, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		auth = usecase.NewAuthUsecase(repo, httpAuthCompanyRepo{auth: repo}, jwt)
	}
	users := usecase.NewUserUsecase(legacy, nil)
	h := handler.New(nil, nil, nil, nil, nil, nil, nil, nil, nil, users)
	h.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.SetAuth(auth, required, []string{authTestOrigin})
	return h.InitRoutes()
}

func authHTTPRequest(router http.Handler, method, path, body, origin string, authorization ...string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	for _, header := range authorization {
		request.Header.Add("Authorization", header)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

func assertAuthStatus(t *testing.T, response *httptest.ResponseRecorder, want int) {
	t.Helper()
	if response.Code != want {
		t.Fatalf("HTTP status = %d, want %d", response.Code, want)
	}
}

func decodeAuthResponse[T any](t *testing.T, response *httptest.ResponseRecorder) T {
	t.Helper()
	var body T
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid JSON response: %v", err)
	}
	return body
}

type httpAuthResponse struct {
	Token   string         `json:"token"`
	User    domain.User    `json:"user"`
	Company domain.Company `json:"company"`
}

type httpAuthClaimsResponse struct {
	Gin   domain.AuthClaims `json:"gin"`
	Go    domain.AuthClaims `json:"go"`
	GinOK bool              `json:"gin_ok"`
	GoOK  bool              `json:"go_ok"`
}

func assertAuthResponseHidesPassword(t *testing.T, response *httptest.ResponseRecorder) {
	t.Helper()
	if strings.Contains(response.Body.String(), `"password_hash"`) ||
		strings.Contains(response.Body.String(), `"password"`) || strings.Contains(response.Body.String(), authTestPassword) {
		t.Fatal("auth response exposes a password or password hash")
	}
}

func authTestUsers(t *testing.T) *httpAuthRepo {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(authTestPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	employeeID := int64(32)
	return &httpAuthRepo{
		owner: domain.User{
			ID: 33, CompanyID: authCompanyID, Role: domain.RoleOwner, EmployeeID: &employeeID,
			Email: "owner@example.test", PasswordHash: string(hash),
		},
		manager: domain.User{
			ID: 36, CompanyID: authCompanyID, Role: domain.RoleManager, EmployeeID: &employeeID,
			Email: "manager@example.test", PasswordHash: string(hash),
		},
	}
}

func authTestLogin(t *testing.T, router http.Handler, email string) string {
	t.Helper()
	body, err := json.Marshal(map[string]string{"email": email, "password": authTestPassword})
	if err != nil {
		t.Fatal(err)
	}
	response := authHTTPRequest(router, http.MethodPost, "/auth/login", string(body), "")
	assertAuthStatus(t, response, http.StatusOK)
	assertAuthResponseHidesPassword(t, response)
	login := decodeAuthResponse[httpAuthResponse](t, response)
	if login.Token == "" || login.User.Email != strings.ToLower(strings.TrimSpace(email)) || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("login response lost its token, user, or cache policy")
	}
	return login.Token
}

func TestAuthHTTPRegisterLoginAndMe(t *testing.T) {
	repo := &httpAuthRepo{}
	router := newHTTPAuthRouter(t, repo, &httpLegacyUserRepo{}, true, true)
	response := authHTTPRequest(router, http.MethodPost, "/auth/register", `{
		"company_name":"Example Company", "owner_name":"  Owner  ", "email":"  Owner@Example.Test  ",
		"password":"`+authTestPassword+`"
	}`, "")
	assertAuthStatus(t, response, http.StatusCreated)
	assertAuthResponseHidesPassword(t, response)
	registration := decodeAuthResponse[httpAuthResponse](t, response)
	if registration.Company.ID != authCompanyID || registration.Company.Name != "Example Company" ||
		registration.Company.Timezone != "Europe/Moscow" || registration.Company.NoReplyThreshold != 2*time.Hour ||
		registration.User.CompanyID != authCompanyID || registration.User.Role != domain.RoleOwner ||
		registration.User.EmployeeID == nil || *registration.User.EmployeeID != 32 || registration.User.Email != "owner@example.test" {
		t.Fatal("registration response lost company defaults or owner identity")
	}
	if repo.registered.Name != "Owner" || repo.registered.Position != "Владелец" || !repo.registered.IsActive ||
		bcrypt.CompareHashAndPassword([]byte(repo.owner.PasswordHash), []byte(authTestPassword)) != nil {
		t.Fatal("registration repository did not receive an active owner and a bcrypt password")
	}
	if registration.Token == "" || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("registration response lost its token or cache policy")
	}
	me := authHTTPRequest(router, http.MethodGet, "/me?company_id=999", "", "", "Bearer "+registration.Token)
	assertAuthStatus(t, me, http.StatusOK)
	assertAuthResponseHidesPassword(t, me)
	identity := decodeAuthResponse[httpAuthResponse](t, me)
	if identity.User.ID != registration.User.ID || identity.Company.ID != authCompanyID ||
		identity.Token != "" || repo.meCompanyID != authCompanyID || repo.meUserID != registration.User.ID || me.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("/me did not use the token identity and company")
	}
	loginToken := authTestLogin(t, router, "  OWNER@Example.Test  ")
	repo.owner = domain.User{}
	assertAuthStatus(t, authHTTPRequest(router, http.MethodGet, "/me", "", "", "Bearer "+loginToken), http.StatusUnauthorized)
}

func TestAuthHTTPPublicRoutesAndErrors(t *testing.T) {
	repo := authTestUsers(t)
	repo.registerErr = domain.ErrConflict
	router := newHTTPAuthRouter(t, repo, &httpLegacyUserRepo{}, true, true)
	assertAuthStatus(t, authHTTPRequest(router, http.MethodGet, "/health", "", ""), http.StatusOK)
	assertAuthStatus(t, authHTTPRequest(router, http.MethodGet, "/health", "", "", "Bearer malformed"), http.StatusOK)
	assertAuthStatus(t, authHTTPRequest(router, http.MethodGet, "/metrics", "", ""), http.StatusOK)
	assertAuthStatus(t, authHTTPRequest(router, http.MethodGet, "/metrics", "", "", "Bearer malformed"), http.StatusOK)
	for _, path := range []string{"/auth/register", "/auth/login"} {
		assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, path, "{", ""), http.StatusBadRequest)
		assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, path, "{", "", "Bearer malformed"), http.StatusBadRequest)
	}
	// Stale/expired Authorization header from frontend localStorage must not block re-login.
	validLoginBody := `{"email":"owner@example.test","password":"` + authTestPassword + `"}`
	assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, "/auth/login", validLoginBody, "", "Bearer stale.expired.token"), http.StatusOK)
	register := `{"company_name":"Example Company","owner_name":"Owner","email":"owner@example.test","password":"` + authTestPassword + `"}`
	assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, "/auth/register", register, ""), http.StatusConflict)
	for _, email := range []string{"owner@example.test", "missing@example.test"} {
		body := `{"email":"` + email + `","password":"wrong-password"}`
		response := authHTTPRequest(router, http.MethodPost, "/auth/login", body, "")
		assertAuthStatus(t, response, http.StatusUnauthorized)
		if got := decodeAuthResponse[map[string]string](t, response); len(got) != 1 || got["error"] != "invalid email or password" {
			t.Fatal("login did not use the common invalid-credentials error")
		}
	}
	withoutJWT := newHTTPAuthRouter(t, repo, &httpLegacyUserRepo{}, false, false)
	for _, path := range []string{"/auth/register", "/auth/login"} {
		assertAuthStatus(t, authHTTPRequest(withoutJWT, http.MethodPost, path, "{}", ""), http.StatusServiceUnavailable)
	}
}

func expiredHTTPAuthToken(t *testing.T, token string) string {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatal("login returned a malformed JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatal(err)
	}
	claims["iat"], claims["exp"] = time.Now().Add(-time.Hour).Unix(), time.Now().Add(-time.Minute).Unix()
	payload, err = json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	// Sign an expired fixture so rejection depends on expiry, rather than a broken signature.
	input := parts[0] + "." + base64.RawURLEncoding.EncodeToString(payload)
	signature := hmac.New(sha256.New, []byte(authTestSecret))
	_, _ = io.WriteString(signature, input)
	return input + "." + base64.RawURLEncoding.EncodeToString(signature.Sum(nil))
}

func TestAuthHTTPMiddlewareOnlyAcceptsValidBearer(t *testing.T) {
	repo := authTestUsers(t)
	for _, tc := range []struct {
		name          string
		required      bool
		anonymousCode int
	}{
		{name: "strict", required: true, anonymousCode: http.StatusUnauthorized},
		{name: "dev session", anonymousCode: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := newHTTPAuthRouter(t, repo, &httpLegacyUserRepo{}, tc.required, true)
			router.GET("/test/claims", func(c *gin.Context) {
				fromGin, ginOK := handler.AuthClaimsFromGin(c)
				fromGo, goOK := domain.AuthClaimsFrom(c.Request.Context())
				c.JSON(http.StatusOK, gin.H{"gin": fromGin, "go": fromGo, "gin_ok": ginOK, "go_ok": goOK})
			})
			token := authTestLogin(t, router, repo.owner.Email)
			anonymous := authHTTPRequest(router, http.MethodGet, "/test/claims", "", "")
			assertAuthStatus(t, anonymous, tc.anonymousCode)
			if tc.anonymousCode == http.StatusOK {
				claims := decodeAuthResponse[httpAuthClaimsResponse](t, anonymous)
				if claims.GinOK || claims.GoOK {
					t.Fatal("anonymous dev session acquired authenticated claims")
				}
			}
			parts := strings.Split(token, ".")
			tampered := parts[0] + "." + parts[1] + "." + strings.Repeat("A", len(parts[2]))
			for _, test := range []struct {
				name    string
				headers []string
			}{
				{name: "empty header", headers: []string{""}},
				{name: "unrecognized scheme", headers: []string{"Basic " + token}},
				{name: "malformed JWT", headers: []string{"Bearer malformed"}},
				{name: "tampered signature", headers: []string{"Bearer " + tampered}},
				{name: "expired signed JWT", headers: []string{"Bearer " + expiredHTTPAuthToken(t, token)}},
				{name: "multiple headers", headers: []string{"Bearer " + token, "Bearer " + token}},
			} {
				t.Run(test.name, func(t *testing.T) {
					response := authHTTPRequest(router, http.MethodGet, "/test/claims", "", "", test.headers...)
					assertAuthStatus(t, response, http.StatusUnauthorized)
					if response.Header().Get("WWW-Authenticate") != "Bearer" {
						t.Fatal("401 did not include a Bearer challenge")
					}
				})
			}
			valid := authHTTPRequest(router, http.MethodGet, "/test/claims", "", "", "bearer "+token)
			assertAuthStatus(t, valid, http.StatusOK)
			claims := decodeAuthResponse[httpAuthClaimsResponse](t, valid)
			if !claims.GinOK || !claims.GoOK {
				t.Fatal("verified JWT identity is missing from Gin or Go context")
			}
			for _, claim := range []domain.AuthClaims{claims.Gin, claims.Go} {
				if claim.UserID != repo.owner.ID || claim.CompanyID != authCompanyID || claim.Role != domain.RoleOwner ||
					claim.EmployeeID == nil || *claim.EmployeeID != *repo.owner.EmployeeID {
					t.Fatal("verified JWT identity did not survive middleware")
				}
			}
		})
	}
}

func TestAuthHTTPCORSPreflightRunsBeforeStrictAuth(t *testing.T) {
	router := newHTTPAuthRouter(t, authTestUsers(t), &httpLegacyUserRepo{}, true, true)
	for _, origin := range []string{authTestOrigin, authTestOrigin + ".invalid", ""} {
		response := authHTTPRequest(router, http.MethodOptions, "/users/invite", "", origin)
		assertAuthStatus(t, response, http.StatusNoContent)
		headers := response.Header()
		if headers.Get("Vary") != "Origin" || response.Body.Len() != 0 {
			t.Fatal("preflight did not return an empty response varying by Origin")
		}
		if origin == authTestOrigin {
			if headers.Get("Access-Control-Allow-Origin") != origin ||
				headers.Get("Access-Control-Expose-Headers") != "X-Request-ID" ||
				!strings.Contains(headers.Get("Access-Control-Allow-Headers"), "Authorization") ||
				!strings.Contains(headers.Get("Access-Control-Allow-Headers"), "Content-Type") ||
				!strings.Contains(headers.Get("Access-Control-Allow-Headers"), "X-Request-ID") ||
				!strings.Contains(headers.Get("Access-Control-Allow-Methods"), "POST") {
				t.Fatal("allowed origin cannot preflight an authenticated JSON POST with X-Request-ID")
			}
		} else if headers.Get("Access-Control-Allow-Origin") != "" || headers.Get("Access-Control-Allow-Headers") != "" ||
			headers.Get("Access-Control-Allow-Methods") != "" || headers.Get("Access-Control-Expose-Headers") != "" {
			t.Fatal("disallowed or missing origin received CORS permission")
		}
	}
	actual := authHTTPRequest(router, http.MethodGet, "/me", "", authTestOrigin)
	assertAuthStatus(t, actual, http.StatusUnauthorized)
	if actual.Header().Get("Access-Control-Allow-Origin") != authTestOrigin ||
		actual.Header().Get("Access-Control-Expose-Headers") != "X-Request-ID" {
		t.Fatal("allowed frontend cannot read the authorization error or X-Request-ID")
	}
}

func TestAuthHTTPInvitationAndLegacyCreationUseOwnerCompany(t *testing.T) {
	repo := authTestUsers(t)
	legacy := &httpLegacyUserRepo{}
	router := newHTTPAuthRouter(t, repo, legacy, true, true)
	owner := "Bearer " + authTestLogin(t, router, repo.owner.Email)
	manager := "Bearer " + authTestLogin(t, router, repo.manager.Email)
	invite := `{"email":" New@Example.Test ","password":"` + authTestPassword + `","employee_id":37,"company_id":999,"role":"owner"}`
	create := `{"email":" Legacy@Example.Test ","password":"` + authTestPassword + `","company_id":999}`
	for _, tc := range []struct{ path, body string }{{"/users/invite", invite}, {"/users", create}} {
		path := tc.path + "?company_id=888"
		assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, path, tc.body, ""), http.StatusUnauthorized)
		assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, path, tc.body, "", manager), http.StatusForbidden)
	}
	assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, "/users", `{"email":"legacy@example.test","password_hash":"client-supplied-hash"}`, "", owner), http.StatusBadRequest)
	if repo.invite.ID != 0 || legacy.created.CompanyID != 0 {
		t.Fatal("invalid or unauthorized user creation reached the repository")
	}
	response := authHTTPRequest(router, http.MethodPost, "/users/invite?company_id=888", invite, "", owner)
	assertAuthStatus(t, response, http.StatusCreated)
	assertAuthResponseHidesPassword(t, response)
	created := decodeAuthResponse[domain.User](t, response)
	if created.ID != 34 || created.Email != "new@example.test" || created.Role != domain.RoleManager || created.EmployeeID == nil || *created.EmployeeID != 37 ||
		repo.invite.CompanyID != authCompanyID || repo.invite.Role != domain.RoleManager ||
		bcrypt.CompareHashAndPassword([]byte(repo.invite.PasswordHash), []byte(authTestPassword)) != nil {
		t.Fatal("invite did not create a manager within the owner company")
	}
	for _, tc := range []struct {
		err  error
		code int
	}{{domain.ErrValidation, http.StatusBadRequest}, {domain.ErrNotFound, http.StatusNotFound}, {domain.ErrConflict, http.StatusConflict}} {
		repo.inviteErr = tc.err
		assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, "/users/invite", invite, "", owner), tc.code)
	}
	response = authHTTPRequest(router, http.MethodPost, "/users?company_id=888", create, "", owner)
	assertAuthStatus(t, response, http.StatusCreated)
	assertAuthResponseHidesPassword(t, response)
	fields := decodeAuthResponse[map[string]json.RawMessage](t, response)
	if len(fields) != 2 || string(fields["id"]) != "35" || string(fields["email"]) != `"legacy@example.test"` ||
		legacy.created.CompanyID != authCompanyID || bcrypt.CompareHashAndPassword([]byte(legacy.created.PasswordHash), []byte(authTestPassword)) != nil {
		t.Fatal("legacy creation did not hash the password and use owner company")
	}
	devRouter := newHTTPAuthRouter(t, repo, legacy, false, true)
	assertAuthStatus(t, authHTTPRequest(devRouter, http.MethodPost, "/users/invite", invite, ""), http.StatusUnauthorized)
	assertAuthStatus(t, authHTTPRequest(devRouter, http.MethodPost, "/users", create, ""), http.StatusUnauthorized)
	localRouter := newHTTPAuthRouter(t, repo, legacy, false, false)
	assertAuthStatus(t, authHTTPRequest(localRouter, http.MethodPost, "/users", create, ""), http.StatusCreated)
	if legacy.created.CompanyID != 999 {
		t.Fatal("dev session did not preserve the legacy company selector")
	}
}

func TestAuthHTTPChecksNonCanonicalPaths(t *testing.T) {
	repo := authTestUsers(t)
	strict := newHTTPAuthRouter(t, repo, &httpLegacyUserRepo{}, true, true)
	assertAuthStatus(t, authHTTPRequest(strict, http.MethodGet, "/me/", "", ""), http.StatusUnauthorized)
	optional := newHTTPAuthRouter(t, repo, &httpLegacyUserRepo{}, false, true)
	assertAuthStatus(t, authHTTPRequest(optional, http.MethodGet, "/me/", "", "", "Bearer invalid"), http.StatusUnauthorized)
}

func TestAuthHTTPRechecksManagerActivity(t *testing.T) {
	for _, tc := range []struct {
		name     string
		required bool
	}{
		{"strict", true},
		{"optional", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := authTestUsers(t)
			repo.company = domain.Company{ID: authCompanyID}
			router := newHTTPAuthRouter(t, repo, &httpLegacyUserRepo{}, tc.required, true)
			manager := "Bearer " + authTestLogin(t, router, repo.manager.Email)
			owner := "Bearer " + authTestLogin(t, router, repo.owner.Email)
			login := `{"email":"manager@example.test","password":"` + authTestPassword + `"}`
			assertAuthStatus(t, authHTTPRequest(router, http.MethodGet, "/me", "", "", manager), http.StatusOK)

			repo.managerInactive = true
			assertAuthStatus(t, authHTTPRequest(router, http.MethodPost, "/auth/login", login, ""), http.StatusUnauthorized)
			assertAuthStatus(t, authHTTPRequest(router, http.MethodGet, "/me", "", "", manager), http.StatusUnauthorized)
			assertAuthStatus(t, authHTTPRequest(router, http.MethodGet, "/me", "", "", owner), http.StatusOK)

			repo.managerAccessErr = errors.New("manager lookup failed")
			assertAuthStatus(t, authHTTPRequest(router, http.MethodGet, "/me", "", "", manager), http.StatusInternalServerError)
		})
	}
}
