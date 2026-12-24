package usecase

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

var (
	apiTokenTestNow    = time.Date(2026, 12, 19, 10, 0, 0, 123456789, time.UTC)
	apiTokenTestSecret = "tca_" + strings.Repeat("A", 43)
	errAPITokenTestDB  = errors.New("database is down")
)

type apiTokenRepoFake struct {
	err      error
	touchErr error
	tokens   []domain.APIToken
	identity *domain.APITokenIdentity

	calls     int
	created   []domain.APIToken
	maxActive int
	companyID int64
	tokenID   int64
	userID    *int64
	hash      string
	touched   [][2]int64
	touchCtx  context.Context
}

func (f *apiTokenRepoFake) CreateWithinLimit(_ context.Context, token *domain.APIToken, maxActive int) error {
	f.calls++
	f.maxActive = maxActive
	f.created = append(f.created, *token)
	if f.err != nil {
		return f.err
	}
	token.ID, token.CreatedAt = 501, apiTokenTestNow
	return nil
}

func (f *apiTokenRepoFake) ListByCompany(_ context.Context, companyID int64, userID *int64) ([]domain.APIToken, error) {
	f.calls++
	f.companyID, f.userID = companyID, userID
	return f.tokens, f.err
}

func (f *apiTokenRepoFake) Revoke(_ context.Context, companyID, tokenID int64, userID *int64) error {
	f.calls++
	f.companyID, f.tokenID, f.userID = companyID, tokenID, userID
	return f.err
}

func (f *apiTokenRepoFake) GetIdentityByHash(_ context.Context, hash string) (*domain.APITokenIdentity, error) {
	f.calls++
	f.hash = hash
	return f.identity, f.err
}

func (f *apiTokenRepoFake) TouchLastUsed(ctx context.Context, companyID, tokenID int64) error {
	f.touched = append(f.touched, [2]int64{companyID, tokenID})
	f.touchCtx = ctx
	return f.touchErr
}

func newAPITokenTestUsecase(repo APITokenRepository, maxTTL time.Duration) *APITokenUsecase {
	u := NewAPITokenUsecase(repo, APITokenOptions{MaxTTL: maxTTL})
	u.now = func() time.Time { return apiTokenTestNow }
	return u
}

func apiTokenTestHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func apiTokenTestClaims(role domain.UserRole) domain.AuthClaims {
	return domain.AuthClaims{UserID: 7, CompanyID: 42, Role: role, EmployeeID: new(int64(19))}
}

func apiTokenTestIdentity(role domain.UserRole) *domain.APITokenIdentity {
	return &domain.APITokenIdentity{
		TokenID: 501, CompanyID: 42, UserID: 7, ExpiresAt: apiTokenTestNow.Add(time.Hour),
		UserCompanyID: 42, Role: role, EmployeeID: new(int64(19)), EmployeeActive: new(true),
	}
}

func TestAPITokenCreate(t *testing.T) {
	t.Parallel()
	for _, role := range []domain.UserRole{domain.RoleOwner, domain.RoleManager} {
		t.Run(string(role), func(t *testing.T) {
			t.Parallel()
			repo := &apiTokenRepoFake{}
			token, secret, err := newAPITokenTestUsecase(repo, 0).Create(t.Context(), apiTokenTestClaims(role), "  Cursor \n", nil)
			if err != nil {
				t.Fatal(err)
			}
			encoded, ok := strings.CutPrefix(secret, "tca_")
			random, decodeErr := base64.RawURLEncoding.DecodeString(encoded)
			if !ok || decodeErr != nil || len(random) < 32 {
				t.Fatalf("unexpected secret format: prefix=%v bytes=%d err=%v", ok, len(random), decodeErr)
			}
			if len(repo.created) != 1 || repo.maxActive != 10 {
				t.Fatalf("created=%d maxActive=%d", len(repo.created), repo.maxActive)
			}
			expiresAt := apiTokenTestNow.Add(30 * 24 * time.Hour).Truncate(time.Microsecond)
			want := domain.APIToken{CompanyID: 42, UserID: 7, Name: "Cursor", TokenHash: apiTokenTestHash(secret), ExpiresAt: expiresAt}
			if repo.created[0] != want {
				t.Fatalf("stored %+v, want %+v", repo.created[0], want)
			}
			want.ID, want.CreatedAt, want.TokenHash = 501, apiTokenTestNow, ""
			if *token != want {
				t.Fatalf("returned %+v, want %+v", *token, want)
			}
		})
	}
}

func TestAPITokenCreateSecretsAreUniqueAndAuthenticate(t *testing.T) {
	t.Parallel()
	repo := &apiTokenRepoFake{identity: apiTokenTestIdentity(domain.RoleOwner)}
	u := newAPITokenTestUsecase(repo, 0)
	seen := make(map[string]bool)
	for i := range 100 {
		_, secret, err := u.Create(t.Context(), apiTokenTestClaims(domain.RoleOwner), "token", nil)
		if err != nil {
			t.Fatal(err)
		}
		if seen[secret] {
			t.Fatal("secret was issued twice")
		}
		seen[secret] = true
		if _, _, err := u.Authenticate(t.Context(), secret); err != nil {
			t.Fatalf("issued secret was rejected: %v", err)
		}
		if repo.hash != repo.created[i].TokenHash {
			t.Fatal("lookup hash differs from the stored hash")
		}
	}
}

func TestAPITokenCreateExpiry(t *testing.T) {
	t.Parallel()
	const day = 24 * time.Hour
	tests := []struct {
		name   string
		maxTTL time.Duration
		days   *int
		want   time.Duration // 0 means ErrValidation
	}{
		{"default", 0, nil, 30 * day},
		{"negative max uses default max", -day, new(90), 90 * day},
		{"one day", 0, new(1), day},
		{"above default max", 0, new(91), 0},
		{"zero", 0, new(0), 0},
		{"negative", 0, new(-1), 0},
		{"smallest int", 0, new(math.MinInt), 0},
		{"largest int", 0, new(math.MaxInt), 0},
		// 213504 days wrap around int64 nanoseconds to about 25 minutes.
		{"overflowing duration", 0, new(213504), 0},
		{"largest int with largest max", math.MaxInt64, new(math.MaxInt), 0},
		{"short max limits default", 7 * day, nil, 7 * day},
		{"short max allows its own length", 7 * day, new(7), 7 * day},
		{"short max rejects more", 7 * day, new(8), 0},
		{"long max keeps default", 365 * day, nil, 30 * day},
		{"partial day is not rounded up", 36 * time.Hour, new(2), 0},
		{"max below a day limits default", time.Hour, nil, time.Hour},
		{"max below a day rejects days", time.Hour, new(1), 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := &apiTokenRepoFake{}
			token, secret, err := newAPITokenTestUsecase(repo, tt.maxTTL).Create(t.Context(), apiTokenTestClaims(domain.RoleManager), "token", tt.days)
			if tt.want == 0 {
				if !errors.Is(err, domain.ErrValidation) || token != nil || secret != "" || repo.calls != 0 {
					t.Fatalf("token=%v err=%v calls=%d", token, err, repo.calls)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if want := apiTokenTestNow.Add(tt.want).Truncate(time.Microsecond); !token.ExpiresAt.Equal(want) {
				t.Fatalf("expires at %v, want %v", token.ExpiresAt, want)
			}
		})
	}
}

func TestAPITokenCreateName(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		input string
		valid bool
	}{
		{"empty", "", false},
		{"blank", " \t\n", false},
		{"128 characters", strings.Repeat("я", 128), true},
		{"128 characters and spaces", "  " + strings.Repeat("я", 128) + "  ", true},
		{"129 characters", strings.Repeat("я", 129), false},
		{"invalid UTF-8", "a\xff", false},
		{"NUL", "a\x00b", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := &apiTokenRepoFake{}
			_, secret, err := newAPITokenTestUsecase(repo, 0).Create(t.Context(), apiTokenTestClaims(domain.RoleOwner), tt.input, nil)
			if tt.valid {
				if err != nil || repo.created[0].Name != strings.TrimSpace(tt.input) {
					t.Fatalf("err=%v created=%+v", err, repo.created)
				}
				return
			}
			if !errors.Is(err, domain.ErrValidation) || secret != "" || repo.calls != 0 {
				t.Fatalf("err=%v calls=%d", err, repo.calls)
			}
		})
	}
}

func TestAPITokenCreateRepositoryError(t *testing.T) {
	t.Parallel()
	for _, repoErr := range []error{domain.ErrConflict, errAPITokenTestDB} {
		repo := &apiTokenRepoFake{err: repoErr}
		token, secret, err := newAPITokenTestUsecase(repo, 0).Create(t.Context(), apiTokenTestClaims(domain.RoleOwner), "token", nil)
		if !errors.Is(err, repoErr) || token != nil || secret != "" {
			t.Fatalf("token=%v err=%v, want %v", token, err, repoErr)
		}
		if strings.Contains(err.Error(), "tca_") || strings.Contains(err.Error(), repo.created[0].TokenHash) {
			t.Fatal("error exposes the secret or its hash")
		}
	}
}

func TestAPITokenManagementRejectsInvalidCaller(t *testing.T) {
	t.Parallel()
	tests := map[string]domain.AuthClaims{
		"no claims":        {},
		"dev owner":        {CompanyID: 42, Role: domain.RoleOwner},
		"manager, no user": {CompanyID: 42, Role: domain.RoleManager},
		"negative user":    {UserID: -1, CompanyID: 42, Role: domain.RoleManager},
		"no company":       {UserID: 7, Role: domain.RoleOwner},
		"negative company": {UserID: 7, CompanyID: -1, Role: domain.RoleManager},
		"unknown role":     {UserID: 7, CompanyID: 42, Role: "admin"},
		"missing role":     {UserID: 7, CompanyID: 42},
	}
	for name, claims := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := &apiTokenRepoFake{}
			u := newAPITokenTestUsecase(repo, 0)
			_, secret, createErr := u.Create(t.Context(), claims, "token", nil)
			_, listErr := u.List(t.Context(), claims)
			revokeErr := u.Revoke(t.Context(), claims, 501)
			for _, err := range []error{createErr, listErr, revokeErr} {
				if !errors.Is(err, domain.ErrForbidden) {
					t.Fatalf("got %v, want ErrForbidden", err)
				}
			}
			if secret != "" || repo.calls != 0 {
				t.Fatalf("repository was called %d times", repo.calls)
			}
		})
	}
}

func checkAPITokenScope(t *testing.T, repo *apiTokenRepoFake, role domain.UserRole) {
	t.Helper()
	if repo.companyID != 42 {
		t.Fatalf("company_id=%d", repo.companyID)
	}
	if role == domain.RoleOwner && repo.userID != nil {
		t.Fatalf("owner is restricted to user %d", *repo.userID)
	}
	if role == domain.RoleManager && (repo.userID == nil || *repo.userID != 7) {
		t.Fatal("manager is not restricted to their own tokens")
	}
}

func TestAPITokenList(t *testing.T) {
	t.Parallel()
	for _, role := range []domain.UserRole{domain.RoleOwner, domain.RoleManager} {
		repo := &apiTokenRepoFake{}
		u := newAPITokenTestUsecase(repo, 0)
		tokens, err := u.List(t.Context(), apiTokenTestClaims(role))
		if err != nil || tokens == nil || len(tokens) != 0 {
			t.Fatalf("tokens=%v err=%v, want an empty non-nil slice", tokens, err)
		}
		checkAPITokenScope(t, repo, role)

		repo.tokens = []domain.APIToken{{ID: 2}, {ID: 1}}
		tokens, err = u.List(t.Context(), apiTokenTestClaims(role))
		if err != nil || len(tokens) != 2 || tokens[0].ID != 2 {
			t.Fatalf("tokens=%v err=%v", tokens, err)
		}

		repo.err = errAPITokenTestDB
		if _, err = u.List(t.Context(), apiTokenTestClaims(role)); !errors.Is(err, errAPITokenTestDB) {
			t.Fatalf("err=%v", err)
		}
	}
}

func TestAPITokenRevoke(t *testing.T) {
	t.Parallel()
	for _, role := range []domain.UserRole{domain.RoleOwner, domain.RoleManager} {
		repo := &apiTokenRepoFake{}
		u := newAPITokenTestUsecase(repo, 0)
		for _, id := range []int64{0, -1} {
			if err := u.Revoke(t.Context(), apiTokenTestClaims(role), id); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("id=%d err=%v", id, err)
			}
		}
		if repo.calls != 0 {
			t.Fatal("invalid ID reached the repository")
		}
		if err := u.Revoke(t.Context(), apiTokenTestClaims(role), 501); err != nil || repo.tokenID != 501 {
			t.Fatalf("token_id=%d err=%v", repo.tokenID, err)
		}
		checkAPITokenScope(t, repo, role)
		for _, repoErr := range []error{domain.ErrNotFound, errAPITokenTestDB} {
			repo.err = repoErr
			if err := u.Revoke(t.Context(), apiTokenTestClaims(role), 501); !errors.Is(err, repoErr) {
				t.Fatalf("err=%v, want %v", err, repoErr)
			}
		}
	}
}

func TestAPITokenAuthenticate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		role  domain.UserRole
		edit  func(*domain.APITokenIdentity)
		valid bool
	}{
		{"owner", domain.RoleOwner, func(*domain.APITokenIdentity) {}, true},
		{"manager", domain.RoleManager, func(*domain.APITokenIdentity) {}, true},
		{"owner without employee", domain.RoleOwner, func(i *domain.APITokenIdentity) { i.EmployeeID, i.EmployeeActive = nil, nil }, true},
		{"expires in a moment", domain.RoleOwner, func(i *domain.APITokenIdentity) { i.ExpiresAt = apiTokenTestNow.Add(1) }, true},
		{"expires now", domain.RoleOwner, func(i *domain.APITokenIdentity) { i.ExpiresAt = apiTokenTestNow }, false},
		{"expired", domain.RoleManager, func(i *domain.APITokenIdentity) { i.ExpiresAt = apiTokenTestNow.Add(-1) }, false},
		{"revoked", domain.RoleOwner, func(i *domain.APITokenIdentity) { i.RevokedAt = new(apiTokenTestNow.Add(-time.Hour)) }, false},
		{"user in another company", domain.RoleOwner, func(i *domain.APITokenIdentity) { i.UserCompanyID = 43 }, false},
		{"unknown role", "admin", func(*domain.APITokenIdentity) {}, false},
		{"empty role", "", func(*domain.APITokenIdentity) {}, false},
		{"unknown role without employee", "admin", func(i *domain.APITokenIdentity) { i.EmployeeID, i.EmployeeActive = nil, nil }, false},
		{"manager without employee", domain.RoleManager, func(i *domain.APITokenIdentity) { i.EmployeeID, i.EmployeeActive = nil, nil }, false},
		{"manager with invalid employee", domain.RoleManager, func(i *domain.APITokenIdentity) { i.EmployeeID = new(int64(0)) }, false},
		{"manager with inactive employee", domain.RoleManager, func(i *domain.APITokenIdentity) { i.EmployeeActive = new(false) }, false},
		{"manager with missing employee", domain.RoleManager, func(i *domain.APITokenIdentity) { i.EmployeeActive = nil }, false},
		{"owner with inactive employee", domain.RoleOwner, func(i *domain.APITokenIdentity) { i.EmployeeActive = new(false) }, false},
		{"owner with missing employee", domain.RoleOwner, func(i *domain.APITokenIdentity) { i.EmployeeActive = nil }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			identity := apiTokenTestIdentity(tt.role)
			tt.edit(identity)
			repo := &apiTokenRepoFake{identity: identity}
			claims, tokenID, err := newAPITokenTestUsecase(repo, 0).Authenticate(t.Context(), apiTokenTestSecret)
			if repo.hash != apiTokenTestHash(apiTokenTestSecret) {
				t.Fatal("repository did not get the SHA-256 of the whole secret")
			}
			if !tt.valid {
				if err != domain.ErrInvalidCredentials || claims != (domain.AuthClaims{}) || tokenID != 0 || len(repo.touched) != 0 {
					t.Fatalf("claims=%+v token=%d err=%v touched=%v", claims, tokenID, err, repo.touched)
				}
				return
			}
			want := domain.AuthClaims{UserID: 7, CompanyID: 42, Role: tt.role, EmployeeID: identity.EmployeeID}
			if err != nil || claims != want || tokenID != 501 {
				t.Fatalf("claims=%+v token=%d err=%v", claims, tokenID, err)
			}
			if len(repo.touched) != 1 || repo.touched[0] != [2]int64{42, 501} {
				t.Fatalf("touched=%v", repo.touched)
			}
		})
	}
}

func TestAPITokenAuthenticateRejectsMalformedSecret(t *testing.T) {
	t.Parallel()
	body := strings.Repeat("A", 43)
	tests := map[string]string{
		"empty":              "",
		"prefix only":        "tca_",
		"no prefix":          strings.Repeat("A", 47),
		"prefix case":        "TCA_" + body,
		"too short":          "tca_" + body[1:],
		"too long":           "tca_" + body + "A",
		"huge":               "tca_" + strings.Repeat("A", 1<<20),
		"standard alphabet":  "tca_+/" + body[2:],
		"padding":            "tca_" + body[1:] + "=",
		"newline":            "tca_" + body[1:] + "\n",
		"surrounding space":  " tca_" + body[1:],
		"trailing bits":      "tca_" + body[1:] + "B",
		"JWT":                "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiI3In0.c2lnbmF0dXJl",
		"non-ASCII contents": "tca_" + strings.Repeat("я", 21) + "A",
	}
	for name, secret := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := &apiTokenRepoFake{identity: apiTokenTestIdentity(domain.RoleOwner)}
			_, _, err := newAPITokenTestUsecase(repo, 0).Authenticate(t.Context(), secret)
			if err != domain.ErrInvalidCredentials || repo.calls != 0 {
				t.Fatalf("err=%v calls=%d", err, repo.calls)
			}
		})
	}
}

func TestAPITokenAuthenticateRepositoryResult(t *testing.T) {
	t.Parallel()
	for _, repoErr := range []error{domain.ErrNotFound, nil} {
		repo := &apiTokenRepoFake{err: repoErr}
		if _, _, err := newAPITokenTestUsecase(repo, 0).Authenticate(t.Context(), apiTokenTestSecret); err != domain.ErrInvalidCredentials {
			t.Fatalf("missing token: got %v, want ErrInvalidCredentials", err)
		}
	}
	for _, repoErr := range []error{errAPITokenTestDB, context.Canceled} {
		repo := &apiTokenRepoFake{err: repoErr}
		_, _, err := newAPITokenTestUsecase(repo, 0).Authenticate(t.Context(), apiTokenTestSecret)
		if !errors.Is(err, repoErr) || errors.Is(err, domain.ErrInvalidCredentials) {
			t.Fatalf("got %v, want %v", err, repoErr)
		}
		if strings.Contains(err.Error(), apiTokenTestSecret) || strings.Contains(err.Error(), apiTokenTestHash(apiTokenTestSecret)) {
			t.Fatal("error exposes the secret or its hash")
		}
	}
}

func TestAPITokenAuthenticateUsesCurrentUserData(t *testing.T) {
	t.Parallel()
	repo := &apiTokenRepoFake{identity: apiTokenTestIdentity(domain.RoleOwner)}
	u := newAPITokenTestUsecase(repo, 0)
	authenticate := func() (domain.AuthClaims, error) {
		claims, _, err := u.Authenticate(t.Context(), apiTokenTestSecret)
		return claims, err
	}
	if claims, err := authenticate(); err != nil || claims.Role != domain.RoleOwner {
		t.Fatalf("claims=%+v err=%v", claims, err)
	}
	repo.identity.Role = domain.RoleManager
	if claims, err := authenticate(); err != nil || claims.Role != domain.RoleManager || *claims.EmployeeID != 19 {
		t.Fatalf("after role change: claims=%+v err=%v", claims, err)
	}
	repo.identity.EmployeeID = new(int64(20))
	if claims, err := authenticate(); err != nil || *claims.EmployeeID != 20 {
		t.Fatalf("after employee change: claims=%+v err=%v", claims, err)
	}
	repo.identity.EmployeeActive = new(false)
	if claims, err := authenticate(); err != domain.ErrInvalidCredentials || claims != (domain.AuthClaims{}) {
		t.Fatalf("after deactivation: claims=%+v err=%v", claims, err)
	}
}

func TestAPITokenAuthenticateTouchInterval(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		lastUsed *time.Time
		want     int
	}{
		{"never used", nil, 1},
		{"used now", new(apiTokenTestNow), 0},
		{"under a minute ago", new(apiTokenTestNow.Add(-time.Minute + 1)), 0},
		{"a minute ago", new(apiTokenTestNow.Add(-time.Minute)), 1},
		{"database clock ahead", new(apiTokenTestNow.Add(time.Second)), 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			identity := apiTokenTestIdentity(domain.RoleOwner)
			identity.LastUsedAt = tt.lastUsed
			repo := &apiTokenRepoFake{identity: identity}
			if _, _, err := newAPITokenTestUsecase(repo, 0).Authenticate(t.Context(), apiTokenTestSecret); err != nil {
				t.Fatal(err)
			}
			if len(repo.touched) != tt.want {
				t.Fatalf("touched %d times, want %d", len(repo.touched), tt.want)
			}
		})
	}
}

// Not parallel: it replaces the default logger.
func TestAPITokenAuthenticateTouchFailure(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	repo := &apiTokenRepoFake{identity: apiTokenTestIdentity(domain.RoleManager), touchErr: errAPITokenTestDB}
	started := time.Now()
	claims, tokenID, err := newAPITokenTestUsecase(repo, 0).Authenticate(t.Context(), apiTokenTestSecret)
	if err != nil || claims.UserID != 7 || tokenID != 501 {
		t.Fatalf("claims=%+v token=%d err=%v", claims, tokenID, err)
	}
	deadline, ok := repo.touchCtx.Deadline()
	if !ok || deadline.Sub(started) > 5*time.Second {
		t.Fatalf("touch deadline=%v set=%v", deadline, ok)
	}
	output := logs.String()
	for _, part := range []string{"level=WARN", "company_id=42", "token_id=501", errAPITokenTestDB.Error()} {
		if !strings.Contains(output, part) {
			t.Fatalf("log %q does not contain %q", output, part)
		}
	}
	if strings.Contains(output, "tca_") || strings.Contains(output, apiTokenTestHash(apiTokenTestSecret)) {
		t.Fatal("log exposes the secret or its hash")
	}
}

func TestAPITokenWithoutRepository(t *testing.T) {
	t.Parallel()
	var typedNil *apiTokenRepoFake
	for _, repo := range []APITokenRepository{nil, typedNil} {
		u := newAPITokenTestUsecase(repo, 0)
		claims := apiTokenTestClaims(domain.RoleOwner)
		_, _, createErr := u.Create(t.Context(), claims, "token", nil)
		_, listErr := u.List(t.Context(), claims)
		_, _, authErr := u.Authenticate(t.Context(), apiTokenTestSecret)
		for _, err := range []error{createErr, listErr, u.Revoke(t.Context(), claims, 501), authErr} {
			if !errors.Is(err, domain.ErrUnavailable) {
				t.Fatalf("got %v, want ErrUnavailable", err)
			}
		}
	}
}
