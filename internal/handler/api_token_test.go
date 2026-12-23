package handler_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/handler"
	"github.com/kraconst/GO_server/internal/usecase"
)

const (
	tokensPath = "/tokens"
	// Пользователи из authTestUsers.
	tokenOwnerID   = 33
	tokenManagerID = 36
)

type tokenTestUser struct {
	companyID int64
	role      domain.UserRole
	active    bool
}

// tokenRepoFake хранит токены в памяти по контракту usecase.APITokenRepository.
type tokenRepoFake struct {
	mu     sync.Mutex
	err    error
	users  map[int64]*tokenTestUser
	tokens []domain.APIToken
	calls  int
}

func newTokenRepoFake() *tokenRepoFake {
	return &tokenRepoFake{users: map[int64]*tokenTestUser{
		tokenOwnerID:   {companyID: authCompanyID, role: domain.RoleOwner, active: true},
		tokenManagerID: {companyID: authCompanyID, role: domain.RoleManager, active: true},
	}}
}

// begin учитывает вызов и возвращает функцию снятия блокировки.
func (r *tokenRepoFake) begin() func() {
	r.mu.Lock()
	r.calls++
	return r.mu.Unlock
}

// update меняет данные между запросами к работающему серверу.
func (r *tokenRepoFake) update(change func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	change()
}

func (r *tokenRepoFake) CreateWithinLimit(_ context.Context, token *domain.APIToken, maxActive int) error {
	defer r.begin()()
	if r.err != nil {
		return r.err
	}
	if user := r.users[token.UserID]; user == nil || user.companyID != token.CompanyID {
		return fmt.Errorf("lock API token user: %w", domain.ErrNotFound)
	}
	active := 0
	for _, t := range r.tokens {
		if t.UserID == token.UserID && t.RevokedAt == nil && t.ExpiresAt.After(time.Now()) {
			active++
		}
	}
	if active >= maxActive {
		return fmt.Errorf("%w: active API token limit reached", domain.ErrConflict)
	}
	token.ID, token.CreatedAt = int64(len(r.tokens)+1), time.Now().UTC()
	r.tokens = append(r.tokens, *token)
	return nil
}

// ListByCompany намеренно оставляет TokenHash: ответ не должен его содержать в любом случае.
func (r *tokenRepoFake) ListByCompany(_ context.Context, companyID int64, userID *int64) ([]domain.APIToken, error) {
	defer r.begin()()
	if r.err != nil {
		return nil, r.err
	}
	var found []domain.APIToken
	for _, t := range r.tokens {
		if t.CompanyID == companyID && (userID == nil || t.UserID == *userID) {
			found = append(found, t)
		}
	}
	return found, nil
}

func (r *tokenRepoFake) Revoke(_ context.Context, companyID, tokenID int64, userID *int64) error {
	defer r.begin()()
	if r.err != nil {
		return r.err
	}
	for i := range r.tokens {
		t := &r.tokens[i]
		if t.ID == tokenID && t.CompanyID == companyID && (userID == nil || t.UserID == *userID) {
			if t.RevokedAt == nil {
				t.RevokedAt = new(time.Now().UTC())
			}
			return nil
		}
	}
	return domain.ErrNotFound
}

func (r *tokenRepoFake) GetIdentityByHash(_ context.Context, hash string) (*domain.APITokenIdentity, error) {
	defer r.begin()()
	if r.err != nil {
		return nil, r.err
	}
	for _, t := range r.tokens {
		if user := r.users[t.UserID]; t.TokenHash == hash && user != nil {
			return &domain.APITokenIdentity{
				TokenID: t.ID, CompanyID: t.CompanyID, UserID: t.UserID, ExpiresAt: t.ExpiresAt,
				RevokedAt: t.RevokedAt, LastUsedAt: t.LastUsedAt, UserCompanyID: user.companyID,
				Role: user.role, EmployeeID: new(int64(32)), EmployeeActive: new(user.active),
			}, nil
		}
	}
	return nil, domain.ErrNotFound
}

func (r *tokenRepoFake) TouchLastUsed(_ context.Context, _, tokenID int64) error {
	defer r.begin()()
	r.tokens[tokenID-1].LastUsedAt = new(time.Now().UTC())
	return nil
}

// tokenHTTPFixture — роутер с настоящим APITokenUsecase поверх tokenRepoFake и перехваченным логом.
type tokenHTTPFixture struct {
	searchHTTPFixture
	repo *tokenRepoFake
	logs *syncBuffer
}

func newTokenHTTPFixture(t *testing.T, install func(*handler.Handler, *usecase.APITokenUsecase)) tokenHTTPFixture {
	t.Helper()
	f := tokenHTTPFixture{repo: newTokenRepoFake(), logs: &syncBuffer{}}
	f.searchHTTPFixture = newSearchHTTPFixture(t, func(h *handler.Handler) {
		tokens := usecase.NewAPITokenUsecase(f.repo, usecase.APITokenOptions{})
		h.SetLogger(slog.New(slog.NewJSONHandler(f.logs, nil)))
		h.SetAPITokens(tokens)
		if install != nil {
			install(h, tokens)
		}
	})
	return f
}

// withoutRequiredAuth включает dev-режим: JWT проверяется, только если он передан.
func withoutRequiredAuth(t *testing.T, h *handler.Handler) {
	t.Helper()
	users := authTestUsers(t)
	jwt, err := usecase.NewJWT(authTestSecret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h.SetAuth(usecase.NewAuthUsecase(users, httpAuthCompanyRepo{auth: users}, jwt), false, nil)
}

func (f tokenHTTPFixture) request(method, path, body string, authorization ...string) *httptest.ResponseRecorder {
	return authHTTPRequest(f.router, method, path, body, "", authorization...)
}

type createdToken struct {
	ID        int64     `json:"id"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
}

func (f tokenHTTPFixture) issue(t *testing.T, bearer string) createdToken {
	t.Helper()
	res := f.request(http.MethodPost, tokensPath, `{"name":"Cursor"}`, bearer)
	assertAuthStatus(t, res, http.StatusCreated)
	return decodeAuthResponse[createdToken](t, res)
}

func (f tokenHTTPFixture) list(t *testing.T, bearer string) []map[string]any {
	t.Helper()
	res := f.request(http.MethodGet, tokensPath, "", bearer)
	assertAuthStatus(t, res, http.StatusOK)
	assertTokenNoStore(t, res)
	return decodeAuthResponse[[]map[string]any](t, res)
}

func assertTokenNoStore(t *testing.T, res *httptest.ResponseRecorder) {
	t.Helper()
	if got := res.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
}

func assertChallenge(t *testing.T, res *httptest.ResponseRecorder) {
	t.Helper()
	assertAuthStatus(t, res, http.StatusUnauthorized)
	if res.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Fatal("missing WWW-Authenticate challenge")
	}
	if msg := assertErrorBody(t, res); msg != "unauthorized" {
		t.Fatalf("error = %q, want unauthorized", msg)
	}
}

func assertKeys(t *testing.T, got map[string]any, want ...string) {
	t.Helper()
	if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, slices.Sorted(slices.Values(want))) {
		t.Fatalf("fields = %v, want %v", keys, want)
	}
}

func TestAPITokensHTTPLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name   string
		bearer func(searchHTTPFixture) string
		userID int64
	}{
		{"owner", func(f searchHTTPFixture) string { return f.owner }, tokenOwnerID},
		{"manager", func(f searchHTTPFixture) string { return f.manager }, tokenManagerID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTokenHTTPFixture(t, nil)
			bearer := tc.bearer(f.searchHTTPFixture)
			if res := f.request(http.MethodGet, tokensPath, "", bearer); res.Code != http.StatusOK || res.Body.String() != "[]" {
				t.Fatalf("empty list = %d %s", res.Code, res.Body)
			}

			res := f.request(http.MethodPost, tokensPath, `{"name":" Cursor ","expires_in_days":7,"user_id":99,"company_id":99}`, bearer)
			assertAuthStatus(t, res, http.StatusCreated)
			assertTokenNoStore(t, res)
			fields := decodeAuthResponse[map[string]any](t, res)
			assertKeys(t, fields, "id", "name", "token", "expires_at", "created_at")
			created := decodeAuthResponse[createdToken](t, res)
			if fields["name"] != "Cursor" || created.ID != 1 || !strings.HasPrefix(created.Token, "tca_") {
				t.Fatalf("unexpected token: id=%d name=%v", created.ID, fields["name"])
			}
			if ttl := created.ExpiresAt.Sub(created.CreatedAt); (ttl - 7*24*time.Hour).Abs() > time.Minute {
				t.Fatalf("lifetime = %v, want 7 days", ttl)
			}
			stored := f.repo.tokens[0]
			if stored.UserID != tc.userID || stored.CompanyID != authCompanyID {
				t.Fatalf("token belongs to user %d of company %d", stored.UserID, stored.CompanyID)
			}

			res = f.request(http.MethodGet, tokensPath, "", bearer)
			if body := res.Body.String(); strings.Contains(body, created.Token) || strings.Contains(body, stored.TokenHash) {
				t.Fatal("token list exposes the secret or its hash")
			}
			list := f.list(t, bearer)
			if len(list) != 1 {
				t.Fatalf("list has %d tokens, want 1", len(list))
			}
			assertKeys(t, list[0], "id", "name", "user_id", "expires_at", "last_used_at", "revoked_at", "created_at")
			if list[0]["user_id"] != float64(tc.userID) || list[0]["last_used_at"] != nil || list[0]["revoked_at"] != nil {
				t.Fatalf("listed token = %v", list[0])
			}

			var revokedAt any
			for i := range 2 {
				res = f.request(http.MethodDelete, tokensPath+"/1", "", bearer)
				assertAuthStatus(t, res, http.StatusNoContent)
				assertTokenNoStore(t, res)
				if res.Body.Len() != 0 {
					t.Fatalf("204 has a body: %s", res.Body)
				}
				got := f.list(t, bearer)[0]["revoked_at"]
				if got == nil || i > 0 && got != revokedAt {
					t.Fatalf("revoked_at = %v after attempt %d, was %v", got, i+1, revokedAt)
				}
				revokedAt = got
			}
		})
	}
}

func TestAPITokensHTTPDefaultLifetime(t *testing.T) {
	f := newTokenHTTPFixture(t, nil)
	for _, body := range []string{`{"name":"a"}`, `{"name":"a","expires_in_days":null}`} {
		res := f.request(http.MethodPost, tokensPath, body, f.owner)
		assertAuthStatus(t, res, http.StatusCreated)
		created := decodeAuthResponse[createdToken](t, res)
		if ttl := created.ExpiresAt.Sub(created.CreatedAt); (ttl - 30*24*time.Hour).Abs() > time.Minute {
			t.Fatalf("%s: lifetime = %v, want 30 days", body, ttl)
		}
	}
}

func TestAPITokensHTTPScope(t *testing.T) {
	f := newTokenHTTPFixture(t, nil)
	ownerToken, managerToken := f.issue(t, f.owner), f.issue(t, f.manager)
	const foreignID = 3
	f.repo.tokens = append(f.repo.tokens, domain.APIToken{ID: foreignID, CompanyID: 99, UserID: 77, Name: "foreign"})

	if list := f.list(t, f.owner); len(list) != 2 {
		t.Fatalf("owner sees %d tokens, want 2 of the company", len(list))
	}
	if list := f.list(t, f.manager); len(list) != 1 || list[0]["id"] != float64(managerToken.ID) {
		t.Fatalf("manager sees %v, want only own token", list)
	}
	for _, tc := range []struct {
		name, bearer string
		id           int64
		status       int
	}{
		{"manager revokes owner's token", f.manager, ownerToken.ID, http.StatusNotFound},
		{"owner revokes another company's token", f.owner, foreignID, http.StatusNotFound},
		{"unknown token", f.owner, 1000, http.StatusNotFound},
		{"owner revokes manager's token", f.owner, managerToken.ID, http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := f.request(http.MethodDelete, fmt.Sprintf("%s/%d", tokensPath, tc.id), "", tc.bearer)
			assertAuthStatus(t, res, tc.status)
			assertTokenNoStore(t, res)
			if tc.status == http.StatusNotFound {
				if msg := assertErrorBody(t, res); msg != "API token not found" {
					t.Fatalf("error = %q", msg)
				}
			}
		})
	}
	if f.repo.tokens[0].RevokedAt != nil || f.repo.tokens[1].RevokedAt == nil || f.repo.tokens[2].RevokedAt != nil {
		t.Fatal("wrong tokens were revoked")
	}
}

func TestAPITokensHTTPValidation(t *testing.T) {
	f := newTokenHTTPFixture(t, nil)
	for _, body := range []string{
		"", "null", "{}", `{"name":" "}`, `{"name":"` + strings.Repeat("я", 129) + `"}`,
		`{"name":"a","expires_in_days":0}`, `{"name":"a","expires_in_days":-1}`, `{"name":"a","expires_in_days":91}`,
	} {
		res := f.request(http.MethodPost, tokensPath, body, f.owner)
		assertAuthStatus(t, res, http.StatusBadRequest)
		assertErrorBody(t, res)
	}
	for _, body := range []string{
		secretMarker, `{"name":"` + secretMarker, `["` + secretMarker + `"]`, `{"name":{"` + secretMarker + `":1}}`,
		`{"name":"a"} ` + secretMarker, `{"name":"a","expires_in_days":"` + secretMarker + `"}`,
		`{"name":"a","expires_in_days":1.5}`, `{"name":"a","expires_in_days":99999999999999999999}`,
	} {
		res := f.request(http.MethodPost, tokensPath, body, f.owner)
		assertAuthStatus(t, res, http.StatusBadRequest)
		if msg := assertErrorBody(t, res); msg != "invalid request body" {
			t.Fatalf("error = %q, want fixed text", msg)
		}
	}
	for _, id := range []string{"0", "-1", "abc", "1.5", "99999999999999999999"} {
		res := f.request(http.MethodDelete, tokensPath+"/"+id, "", f.owner)
		assertAuthStatus(t, res, http.StatusBadRequest)
		assertErrorBody(t, res)
	}
	res := f.request(http.MethodPost, tokensPath, `{"name":"`+strings.Repeat("a", 1<<20)+`"}`, f.owner)
	assertAuthStatus(t, res, http.StatusRequestEntityTooLarge)
	if f.repo.calls != 0 {
		t.Fatalf("invalid requests reached the repository %d times", f.repo.calls)
	}
}

func TestAPITokensHTTPLimit(t *testing.T) {
	f := newTokenHTTPFixture(t, nil)
	for range usecase.MaxActiveAPITokens {
		f.issue(t, f.manager)
	}
	res := f.request(http.MethodPost, tokensPath, `{"name":"one more"}`, f.manager)
	assertAuthStatus(t, res, http.StatusConflict)
	assertTokenNoStore(t, res)
	if msg := assertErrorBody(t, res); msg != "active API token limit (10) reached; revoke an existing token first" {
		t.Fatalf("error = %q", msg)
	}
	// Лимит личный, и отзыв освобождает место.
	f.issue(t, f.owner)
	assertAuthStatus(t, f.request(http.MethodDelete, tokensPath+"/1", "", f.manager), http.StatusNoContent)
	f.issue(t, f.manager)
}

var tokenRoutes = []struct{ method, path, body string }{
	{http.MethodGet, tokensPath, ""},
	{http.MethodPost, tokensPath, `{"name":"a"}`},
	{http.MethodDelete, tokensPath + "/1", ""},
}

func TestAPITokensHTTPRequiresJWTUser(t *testing.T) {
	forEachAuthMode(t, func(t *testing.T, required bool) {
		f := newTokenHTTPFixture(t, func(h *handler.Handler, _ *usecase.APITokenUsecase) {
			if !required {
				withoutRequiredAuth(t, h)
			}
		})
		secret := f.issue(t, f.owner).Token
		calls := f.repo.calls
		for _, route := range tokenRoutes {
			for _, authorization := range [][]string{nil, {"Bearer not-a-token"}, {"Bearer " + secret}, {f.owner, f.owner}} {
				assertChallenge(t, f.request(route.method, route.path+"?company_id=31", route.body, authorization...))
			}
		}
		if f.repo.calls != calls {
			t.Fatal("unauthenticated requests reached the repository")
		}
	})
}

func TestCreateAPITokenHTTPDeletedUser(t *testing.T) {
	f := newTokenHTTPFixture(t, nil)
	delete(f.repo.users, tokenOwnerID)
	res := f.request(http.MethodPost, tokensPath, `{"name":"a"}`, f.owner)
	assertChallenge(t, res)
	assertTokenNoStore(t, res)
}

func TestAPITokensHTTPWithoutService(t *testing.T) {
	for name, service := range map[string]handler.APITokenService{
		"nil":           nil,
		"typed nil":     (*usecase.APITokenUsecase)(nil),
		"no repository": usecase.NewAPITokenUsecase(nil, usecase.APITokenOptions{}),
	} {
		t.Run(name, func(t *testing.T) {
			f := newSearchHTTPFixture(t, func(h *handler.Handler) { h.SetAPITokens(service) })
			for _, route := range tokenRoutes {
				res := authHTTPRequest(f.router, route.method, route.path, route.body, "", f.manager)
				assertAuthStatus(t, res, http.StatusServiceUnavailable)
				if msg := assertErrorBody(t, res); msg != "service unavailable" {
					t.Fatalf("error = %q", msg)
				}
				assertChallenge(t, authHTTPRequest(f.router, route.method, route.path, route.body, ""))
			}
		})
	}
}

func TestAPITokensHTTPInternalError(t *testing.T) {
	f := newTokenHTTPFixture(t, nil)
	f.repo.err = errors.New("db is down: " + secretMarker)
	for _, route := range tokenRoutes {
		res := f.request(route.method, route.path, route.body, f.owner)
		assertAuthStatus(t, res, http.StatusInternalServerError)
		if msg := assertErrorBody(t, res); msg != "internal server error" {
			t.Fatalf("error = %q", msg)
		}
	}
	if got := strings.Count(f.logs.String(), secretMarker); got != len(tokenRoutes) {
		t.Fatalf("access log has %d failure reasons, want %d", got, len(tokenRoutes))
	}
}
