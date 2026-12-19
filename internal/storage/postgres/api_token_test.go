package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
)

type apiTokenFixture struct {
	searchFixture
	tokens *postgres.APITokenStorage
}

func newAPITokenTestDB(t *testing.T) apiTokenFixture {
	t.Helper()
	f := newSearchTestDB(t)
	const fixtures = `
		INSERT INTO users (id, company_id, email, password_hash, role, employee_id) VALUES
			(701, 101, 'token-owner@example.test', 'fixture-hash', 'owner', NULL),
			(702, 101, 'token-anna@example.test', 'fixture-hash', 'manager', 201),
			(703, 101, 'token-boris@example.test', 'fixture-hash', 'manager', 202),
			(704, 102, 'token-other@example.test', 'fixture-hash', 'owner', NULL);
	`
	if _, err := f.db.ExecContext(f.ctx, fixtures); err != nil {
		t.Fatalf("seed API token fixtures: %v", err)
	}
	return apiTokenFixture{searchFixture: f, tokens: postgres.NewAPITokenStorage(f.db)}
}

func apiTokenHash(n int) string {
	return fmt.Sprintf("%064x", n)
}

func newAPIToken(companyID, userID int64, n int) *domain.APIToken {
	return &domain.APIToken{
		CompanyID: companyID,
		UserID:    userID,
		Name:      fmt.Sprintf("token %d", n),
		TokenHash: apiTokenHash(n),
		ExpiresAt: time.Now().UTC().Add(24 * time.Hour).Truncate(time.Microsecond),
	}
}

func (f apiTokenFixture) create(t *testing.T, companyID, userID int64, n int) *domain.APIToken {
	t.Helper()
	token := newAPIToken(companyID, userID, n)
	if err := f.tokens.CreateWithinLimit(f.ctx, token, 10); err != nil {
		t.Fatalf("create token %d: %v", n, err)
	}
	return token
}

func (f apiTokenFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.db.ExecContext(f.ctx, query, args...); err != nil {
		t.Fatal(err)
	}
}

func (f apiTokenFixture) identity(t *testing.T, n int) *domain.APITokenIdentity {
	t.Helper()
	identity, err := f.tokens.GetIdentityByHash(f.ctx, apiTokenHash(n))
	if err != nil {
		t.Fatalf("identity of token %d: %v", n, err)
	}
	return identity
}

func TestAPITokenCreatePostgres(t *testing.T) {
	f := newAPITokenTestDB(t)

	t.Run("database sets id and created_at", func(t *testing.T) {
		token := newAPIToken(searchCompanyA, searchAnnaUser, 1)
		clientTime := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
		token.CreatedAt = clientTime
		if err := f.tokens.CreateWithinLimit(f.ctx, token, 1); err != nil {
			t.Fatal(err)
		}
		if token.ID <= 0 || token.CreatedAt.IsZero() || token.CreatedAt.Equal(clientTime) {
			t.Fatalf("generated fields: id=%d created_at=%v", token.ID, token.CreatedAt)
		}
		var stored domain.APIToken
		const query = `SELECT id, company_id, user_id, name, token_hash, expires_at, last_used_at, revoked_at, created_at FROM api_tokens WHERE id = $1`
		if err := f.db.GetContext(f.ctx, &stored, query, token.ID); err != nil {
			t.Fatal(err)
		}
		if stored.CompanyID != searchCompanyA || stored.UserID != searchAnnaUser || stored.Name != "token 1" || stored.TokenHash != apiTokenHash(1) ||
			!stored.ExpiresAt.Equal(token.ExpiresAt) || !stored.CreatedAt.Equal(token.CreatedAt) || stored.LastUsedAt != nil || stored.RevokedAt != nil {
			t.Fatalf("stored token = %+v", stored)
		}
	})

	t.Run("user must belong to the company", func(t *testing.T) {
		for _, ids := range [][2]int64{{searchCompanyB, searchAnnaUser}, {searchCompanyA, searchOtherOwnerUser}, {searchCompanyA, searchMissingID}} {
			if err := f.tokens.CreateWithinLimit(f.ctx, newAPIToken(ids[0], ids[1], 2), 10); !errors.Is(err, domain.ErrNotFound) {
				t.Errorf("company %d user %d: error = %v, want %v", ids[0], ids[1], err, domain.ErrNotFound)
			}
		}
	})

	t.Run("errors do not disclose the hash", func(t *testing.T) {
		duplicate := newAPIToken(searchCompanyB, searchOtherOwnerUser, 1)
		expired := newAPIToken(searchCompanyA, searchOwnerUser, 3)
		expired.ExpiresAt = time.Now().UTC().Add(-time.Hour)
		for name, token := range map[string]*domain.APIToken{"duplicate": duplicate, "check violation": expired} {
			err := f.tokens.CreateWithinLimit(f.ctx, token, 10)
			if err == nil {
				t.Fatalf("%s: expected an error", name)
			}
			if (name == "duplicate") != errors.Is(err, domain.ErrConflict) {
				t.Errorf("%s: unexpected error class: %v", name, err)
			}
			if strings.Contains(err.Error(), token.TokenHash) {
				t.Errorf("%s: error text contains the token hash", name)
			}
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) {
				t.Errorf("%s: PostgreSQL diagnostics are still reachable", name)
			}
			if token.ID != 0 || !token.CreatedAt.IsZero() {
				t.Errorf("%s: rejected token was modified: %+v", name, token)
			}
		}
	})
}

func TestAPITokenLimitPostgres(t *testing.T) {
	f := newAPITokenTestDB(t)
	const limit = 2
	create := func(companyID, userID int64, n int) error {
		return f.tokens.CreateWithinLimit(f.ctx, newAPIToken(companyID, userID, n), limit)
	}
	first := f.create(t, searchCompanyA, searchAnnaUser, 1)
	second := f.create(t, searchCompanyA, searchAnnaUser, 2)
	if err := create(searchCompanyA, searchAnnaUser, 3); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("over the limit: %v, want %v", err, domain.ErrConflict)
	}
	if err := create(searchCompanyA, searchBorisUser, 4); err != nil {
		t.Fatalf("another user shares the limit: %v", err)
	}

	if err := f.tokens.Revoke(f.ctx, searchCompanyA, first.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := create(searchCompanyA, searchAnnaUser, 5); err != nil {
		t.Fatalf("revoked token counted as active: %v", err)
	}
	if err := create(searchCompanyA, searchAnnaUser, 6); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("limit after revocation: %v, want %v", err, domain.ErrConflict)
	}
	f.exec(t, `UPDATE api_tokens SET created_at = NOW() - INTERVAL '2 days', expires_at = NOW() - INTERVAL '1 day' WHERE id = $1`, second.ID)
	if err := create(searchCompanyA, searchAnnaUser, 7); err != nil {
		t.Fatalf("expired token counted as active: %v", err)
	}
	if err := create(searchCompanyA, searchAnnaUser, 8); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("limit after expiry: %v, want %v", err, domain.ErrConflict)
	}
}

func TestAPITokenConcurrentLimitPostgres(t *testing.T) {
	f := newAPITokenTestDB(t)
	const attempts, limit = 12, 3
	start := make(chan struct{})
	results := make(chan error, attempts)
	for n := range attempts {
		go func() {
			<-start
			results <- f.tokens.CreateWithinLimit(f.ctx, newAPIToken(searchCompanyA, searchAnnaUser, n+1), limit)
		}()
	}
	close(start)
	created := 0
	for range attempts {
		if err := <-results; err == nil {
			created++
		} else if !errors.Is(err, domain.ErrConflict) {
			t.Errorf("unexpected error: %v", err)
		}
	}
	var stored int
	if err := f.db.GetContext(f.ctx, &stored, `SELECT COUNT(*) FROM api_tokens`); err != nil {
		t.Fatal(err)
	}
	if created != limit || stored != limit {
		t.Fatalf("created = %d, stored = %d, want %d", created, stored, limit)
	}
}

func TestAPITokenListPostgres(t *testing.T) {
	f := newAPITokenTestDB(t)
	owner, anna, missing := searchOwnerUser, searchAnnaUser, searchMissingID
	ownerToken := f.create(t, searchCompanyA, owner, 1)
	annaOld := f.create(t, searchCompanyA, anna, 2)
	annaNew := f.create(t, searchCompanyA, anna, 3)
	other := f.create(t, searchCompanyB, searchOtherOwnerUser, 4)
	// The equal created_at of two tokens leaves the order to the id.
	f.exec(t, `UPDATE api_tokens SET created_at = '2026-12-01T10:00:00Z' WHERE id IN ($1, $2)`, annaOld.ID, annaNew.ID)
	f.exec(t, `UPDATE api_tokens SET created_at = '2026-12-02T10:00:00Z' WHERE id = $1`, ownerToken.ID)
	if err := f.tokens.Revoke(f.ctx, searchCompanyA, annaOld.ID, nil); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		companyID int64
		userID    *int64
		want      []int64
	}{
		{"whole company", searchCompanyA, nil, []int64{ownerToken.ID, annaNew.ID, annaOld.ID}},
		{"one user", searchCompanyA, &anna, []int64{annaNew.ID, annaOld.ID}},
		{"other company", searchCompanyB, nil, []int64{other.ID}},
		{"user of another company", searchCompanyB, &anna, []int64{}},
		{"unknown user", searchCompanyA, &missing, []int64{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tokens, err := f.tokens.ListByCompany(f.ctx, tc.companyID, tc.userID)
			if err != nil || tokens == nil {
				t.Fatalf("list = %v, %v", tokens, err)
			}
			got := make([]int64, 0, len(tokens))
			for _, token := range tokens {
				got = append(got, token.ID)
				if token.CompanyID != tc.companyID || token.Name == "" || token.ExpiresAt.IsZero() || token.TokenHash != "" {
					t.Errorf("unexpected metadata: %+v", token)
				}
				if (token.RevokedAt != nil) != (token.ID == annaOld.ID) {
					t.Errorf("token %d revoked_at = %v", token.ID, token.RevokedAt)
				}
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ids = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAPITokenRevokePostgres(t *testing.T) {
	f := newAPITokenTestDB(t)
	anna, boris := searchAnnaUser, searchBorisUser
	token := f.create(t, searchCompanyA, anna, 1)

	for _, tc := range []struct {
		name               string
		companyID, tokenID int64
		userID             *int64
	}{
		{"other company", searchCompanyB, token.ID, nil},
		{"other company with the owner of the token", searchCompanyB, token.ID, &anna},
		{"other user", searchCompanyA, token.ID, &boris},
		{"missing token", searchCompanyA, searchMissingID, nil},
	} {
		if err := f.tokens.Revoke(f.ctx, tc.companyID, tc.tokenID, tc.userID); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s: error = %v, want %v", tc.name, err, domain.ErrNotFound)
		}
	}
	if got := f.identity(t, 1).RevokedAt; got != nil {
		t.Fatalf("rejected revocation set revoked_at = %v", got)
	}

	if err := f.tokens.Revoke(f.ctx, searchCompanyA, token.ID, &anna); err != nil {
		t.Fatal(err)
	}
	first := f.identity(t, 1).RevokedAt
	if first == nil {
		t.Fatal("revoked_at is not set")
	}
	for _, userID := range []*int64{&anna, nil} {
		if err := f.tokens.Revoke(f.ctx, searchCompanyA, token.ID, userID); err != nil {
			t.Fatalf("repeated revocation: %v", err)
		}
	}
	if again := f.identity(t, 1).RevokedAt; again == nil || !again.Equal(*first) {
		t.Fatalf("revoked_at changed from %v to %v", first, again)
	}

	byOwner := f.create(t, searchCompanyA, boris, 2)
	if err := f.tokens.Revoke(f.ctx, searchCompanyA, byOwner.ID, nil); err != nil {
		t.Fatalf("revocation without a user filter: %v", err)
	}
}

func TestAPITokenIdentityPostgres(t *testing.T) {
	f := newAPITokenTestDB(t)
	token := f.create(t, searchCompanyA, searchAnnaUser, 1)
	f.create(t, searchCompanyA, searchOwnerUser, 2)

	if _, err := f.tokens.GetIdentityByHash(f.ctx, apiTokenHash(99)); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown hash: %v, want %v", err, domain.ErrNotFound)
	}
	got := f.identity(t, 1)
	if got.TokenID != token.ID || got.CompanyID != searchCompanyA || got.UserID != searchAnnaUser || got.UserCompanyID != searchCompanyA ||
		!got.ExpiresAt.Equal(token.ExpiresAt) || got.RevokedAt != nil || got.LastUsedAt != nil {
		t.Fatalf("identity = %+v", got)
	}
	// check compares the user data, which must follow every change below.
	check := func(step string, n int, role domain.UserRole, employeeID *int64, active *bool) {
		t.Helper()
		got := f.identity(t, n)
		if got.Role != role || !reflect.DeepEqual(got.EmployeeID, employeeID) || !reflect.DeepEqual(got.EmployeeActive, active) {
			t.Fatalf("%s: identity = %+v", step, got)
		}
	}
	anna, boris, foreign, yes, no := searchAnna, searchBoris, int64(203), true, false
	check("manager", 1, domain.RoleManager, &anna, &yes)
	check("owner without an employee", 2, domain.RoleOwner, nil, nil)

	f.exec(t, `UPDATE employees SET is_active = false WHERE id = $1`, anna)
	check("deactivated employee", 1, domain.RoleManager, &anna, &no)
	f.exec(t, `UPDATE users SET employee_id = $1 WHERE id = $2`, boris, searchAnnaUser)
	check("another employee", 1, domain.RoleManager, &boris, &yes)
	f.exec(t, `UPDATE users SET employee_id = $1 WHERE id = $2`, foreign, searchAnnaUser)
	check("employee of another company", 1, domain.RoleManager, &foreign, nil)
	f.exec(t, `UPDATE users SET role = 'owner', employee_id = NULL WHERE id = $1`, searchAnnaUser)
	check("promoted to owner", 1, domain.RoleOwner, nil, nil)

	// Expired and revoked tokens, and a user moved elsewhere, are still returned.
	f.exec(t, `UPDATE api_tokens SET created_at = NOW() - INTERVAL '2 days', expires_at = NOW() - INTERVAL '1 day', revoked_at = NOW() WHERE id = $1`, token.ID)
	f.exec(t, `UPDATE users SET company_id = $1 WHERE id = $2`, searchCompanyB, searchAnnaUser)
	got = f.identity(t, 1)
	if got.RevokedAt == nil || !got.ExpiresAt.Before(time.Now()) || got.CompanyID != searchCompanyA || got.UserCompanyID != searchCompanyB {
		t.Fatalf("inactive token identity = %+v", got)
	}
}

func TestAPITokenTouchLastUsedPostgres(t *testing.T) {
	f := newAPITokenTestDB(t)
	token := f.create(t, searchCompanyA, searchAnnaUser, 1)
	f.create(t, searchCompanyA, searchAnnaUser, 2)
	touch := func(companyID, tokenID int64) *time.Time {
		t.Helper()
		if err := f.tokens.TouchLastUsed(f.ctx, companyID, tokenID); err != nil {
			t.Fatalf("touch: %v", err)
		}
		return f.identity(t, 1).LastUsedAt
	}
	// age moves last_used_at into the past and returns the stored value.
	age := func(interval string) time.Time {
		t.Helper()
		f.exec(t, `UPDATE api_tokens SET last_used_at = NOW() - $1::text::interval WHERE id = $2`, interval, token.ID)
		return *f.identity(t, 1).LastUsedAt
	}

	if got := touch(searchCompanyB, token.ID); got != nil {
		t.Fatalf("touch from another company set last_used_at = %v", got)
	}
	if got := touch(searchCompanyA, searchMissingID); got != nil {
		t.Fatalf("touch of a missing token set last_used_at = %v", got)
	}
	first := touch(searchCompanyA, token.ID)
	if first == nil {
		t.Fatal("first touch did not set last_used_at")
	}
	if got := touch(searchCompanyA, token.ID); !got.Equal(*first) {
		t.Fatalf("immediate touch changed last_used_at from %v to %v", first, got)
	}
	recent := age("30 seconds")
	if got := touch(searchCompanyA, token.ID); !got.Equal(recent) {
		t.Fatalf("touch within a minute changed last_used_at from %v to %v", recent, got)
	}
	stale := age("61 seconds")
	if got := touch(searchCompanyA, token.ID); !got.After(stale) {
		t.Fatalf("touch after a minute kept last_used_at = %v", got)
	}
	if got := f.identity(t, 2).LastUsedAt; got != nil {
		t.Fatalf("another token was touched: %v", got)
	}
}

func TestAPITokenStorageHonoursContextPostgres(t *testing.T) {
	f := newAPITokenTestDB(t)
	ctx, cancel := context.WithCancel(f.ctx)
	cancel()
	if _, err := f.tokens.GetIdentityByHash(ctx, apiTokenHash(1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want %v", err, context.Canceled)
	}
}

func TestAPITokenMigrationUpDownUpPostgres(t *testing.T) {
	ctx, tx := migrationTestTransaction(t)
	createMigrationTestSchema(t, ctx, tx, "api_tokens")
	for _, name := range []string{
		"000001_init_schema.up.sql",
		"000003_create_contacts_and_chats.up.sql",
		"000011_auth_and_access_logs.up.sql",
	} {
		applyMigrationFile(t, ctx, tx, name)
	}
	assertSchema := func(exists bool) {
		t.Helper()
		var got struct {
			Tables      int `db:"tables"`
			Columns     int `db:"columns"`
			Indexes     int `db:"indexes"`
			Constraints int `db:"constraints"`
		}
		const query = `
			SELECT
				(SELECT COUNT(*) FROM information_schema.tables
				 WHERE table_schema = current_schema() AND table_name = 'api_tokens') AS tables,
				(SELECT COUNT(*) FROM information_schema.columns
				 WHERE table_schema = current_schema() AND table_name = 'access_logs' AND column_name = 'api_token_id') AS columns,
				(SELECT COUNT(*) FROM pg_indexes
				 WHERE schemaname = current_schema() AND indexname IN ('idx_api_tokens_company_user', 'idx_access_logs_api_token_id')) AS indexes,
				(SELECT COUNT(*) FROM pg_constraint c JOIN pg_namespace n ON n.oid = c.connamespace
				 WHERE n.nspname = current_schema() AND c.conname IN ('uq_api_tokens_token_hash', 'chk_api_tokens_expires_at')) AS constraints
		`
		if err := tx.GetContext(ctx, &got, query); err != nil {
			t.Fatal(err)
		}
		want := got
		want.Tables, want.Columns, want.Indexes, want.Constraints = 0, 0, 0, 0
		if exists {
			want.Tables, want.Columns, want.Indexes, want.Constraints = 1, 1, 2, 2
		}
		if got != want {
			t.Fatalf("schema objects = %+v, want %+v", got, want)
		}
	}
	const up, down = "000020_api_tokens.up.sql", "000020_api_tokens.down.sql"
	assertSchema(false)
	applyMigrationFile(t, ctx, tx, up)
	assertSchema(true)
	applyMigrationFile(t, ctx, tx, up)
	assertSchema(true)

	execMigrationSQL(t, ctx, tx, `
		INSERT INTO companies (id, name) VALUES (1, 'Company');
		INSERT INTO users (id, company_id, email, password_hash) VALUES (1, 1, 'migration@example.test', 'fixture-hash');
		INSERT INTO api_tokens (id, company_id, user_id, name, token_hash, expires_at)
			VALUES (1, 1, 1, 'token', repeat('a', 64), NOW() + INTERVAL '1 day');
		INSERT INTO access_logs (company_id, user_id, action, api_token_id) VALUES (1, 1, 'mcp:read_messages', 1);
	`)
	applyMigrationFile(t, ctx, tx, down)
	assertSchema(false)
	applyMigrationFile(t, ctx, tx, down)
	assertSchema(false)
	applyMigrationFile(t, ctx, tx, up)
	assertSchema(true)

	var entries int
	if err := tx.GetContext(ctx, &entries, `SELECT COUNT(*) FROM access_logs WHERE action = 'mcp:read_messages' AND api_token_id IS NULL`); err != nil {
		t.Fatal(err)
	}
	if entries != 1 {
		t.Fatalf("access log entries after down/up = %d, want 1", entries)
	}
}
