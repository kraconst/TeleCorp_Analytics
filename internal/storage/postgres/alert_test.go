package postgres_test

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
)

// Set TEST_POSTGRES_DSN to run these checks against an actual PostgreSQL server.
// All tables live in a unique schema which is removed at the end of the test.
func TestAlertPostgresLifecycle(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set TEST_POSTGRES_DSN to run PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin, err := sqlx.ConnectContext(ctx, "pgx", dsn)
	if err != nil {
		t.Fatalf("connect to test PostgreSQL: %v", err)
	}
	defer admin.Close()
	schema := fmt.Sprintf("alert_test_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create test schema: %v", err)
	}
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if _, err := admin.ExecContext(cleanupCtx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("clean test schema: %v", err)
		}
	}()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse test DSN: %v", err)
	}
	cfg.RuntimeParams["search_path"] = schema
	db := sqlx.NewDb(stdlib.OpenDB(*cfg), "pgx")
	defer db.Close()
	apply := func(name string) {
		t.Helper()
		sql, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", name))
		if err != nil {
			t.Fatalf("read migration: %v", err)
		}
		if _, err := db.ExecContext(ctx, string(sql)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	apply("000001_init_schema.up.sql")
	apply("000003_create_contacts_and_chats.up.sql")
	apply("000005_create_alerts.up.sql")
	// Reapplying the up migration must also be safe for initialized databases.
	apply("000005_create_alerts.up.sql")
	apply("000009_unique_active_alerts.up.sql")
	apply("000016_chat_tags.up.sql")
	apply("000017_custom_alert_rules.up.sql")
	apply("000019_confirmed_personal_chats.up.sql")
	const fixtures = `
		INSERT INTO companies (id, name) VALUES (1, 'First'), (2, 'Second');
		INSERT INTO employees (id, company_id, name) VALUES (1, 1, 'First'), (2, 2, 'Second');
		INSERT INTO accounts (id, company_id, employee_id, phone) VALUES (1, 1, 1, '+1001'), (2, 2, 2, '+1002');
		INSERT INTO contacts (id, company_id, telegram_user_id, name) VALUES (1, 1, 1, 'First'), (2, 2, 2, 'Second');
		INSERT INTO chats (id, account_id, contact_id) VALUES (10, 1, 1), (20, 2, 2);
	`
	if _, err := db.ExecContext(ctx, fixtures); err != nil {
		t.Fatal(err)
	}
	repo := postgres.NewAlertStorage(db)
	createdAt := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	create := func(companyID, chatID int64, kind domain.AlertType) int64 {
		t.Helper()
		id, err := repo.Create(ctx, domain.Alert{CompanyID: companyID, ChatID: chatID, Type: kind, CreatedAt: createdAt})
		if err != nil {
			t.Fatalf("create alert: %v", err)
		}
		return id
	}
	first := create(1, 10, domain.AlertTypeNoReply)
	second := create(1, 10, domain.AlertTypeComplaint)
	otherCompany := create(2, 20, domain.AlertTypeUrgent)
	if duplicate := create(1, 10, domain.AlertTypeComplaint); duplicate != 0 {
		t.Fatalf("duplicate active alert was inserted: %d", duplicate)
	}
	alerts, err := repo.ListActiveByCompany(ctx, 1)
	if err != nil || len(alerts) != 2 {
		t.Fatalf("list active alerts: %+v, %v", alerts, err)
	}
	if alerts[0].ID != second || alerts[1].ID != first || !alerts[0].CreatedAt.Equal(createdAt) || alerts[0].ResolvedAt != nil {
		t.Fatalf("unexpected mapping/order: %+v", alerts)
	}
	if err := repo.Resolve(ctx, 1, otherCompany); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-company resolution must be denied, got %v", err)
	}
	if err := repo.Resolve(ctx, 1, 999999); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected not found for missing alert, got %v", err)
	}
	if err := repo.Resolve(ctx, 1, first); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	var firstResolution time.Time
	if err := db.GetContext(ctx, &firstResolution, "SELECT resolved_at FROM alerts WHERE id = $1", first); err != nil {
		t.Fatal(err)
	}
	if err := repo.Resolve(ctx, 1, first); err != nil {
		t.Fatalf("repeat resolve: %v", err)
	}
	var secondResolution time.Time
	if err := db.GetContext(ctx, &secondResolution, "SELECT resolved_at FROM alerts WHERE id = $1", first); err != nil || !firstResolution.Equal(secondResolution) {
		t.Fatalf("repeat resolve changed timestamp: %v -> %v (%v)", firstResolution, secondResolution, err)
	}
	alerts, err = repo.ListActiveByCompany(ctx, 1)
	if err != nil || len(alerts) != 1 || alerts[0].ID != second {
		t.Fatalf("resolved alert remains active: %+v, %v", alerts, err)
	}
	activeFiltered, err := repo.ListByCompany(ctx, 1, domain.AlertFilter{Resolved: domain.AlertResolvedFalse})
	if err != nil || len(activeFiltered) != 1 || activeFiltered[0].ID != second {
		t.Fatalf("ListByCompany(resolved=false): %+v, %v", activeFiltered, err)
	}
	resolvedFiltered, err := repo.ListByCompany(ctx, 1, domain.AlertFilter{Resolved: domain.AlertResolvedTrue})
	if err != nil || len(resolvedFiltered) != 1 || resolvedFiltered[0].ID != first || resolvedFiltered[0].ResolvedAt == nil {
		t.Fatalf("ListByCompany(resolved=true): %+v, %v", resolvedFiltered, err)
	}
	allFiltered, err := repo.ListByCompany(ctx, 1, domain.AlertFilter{Resolved: domain.AlertResolvedAll})
	if err != nil || len(allFiltered) != 2 || allFiltered[0].ID != second || allFiltered[1].ID != first {
		t.Fatalf("ListByCompany(resolved=all): %+v, %v", allFiltered, err)
	}
	complaintType := domain.AlertTypeComplaint
	byType, err := repo.ListByCompany(ctx, 1, domain.AlertFilter{Resolved: domain.AlertResolvedAll, Type: &complaintType})
	if err != nil || len(byType) != 1 || byType[0].ID != second {
		t.Fatalf("ListByCompany(resolved=all, type=complaint): %+v, %v", byType, err)
	}
	noReplyType := domain.AlertTypeNoReply
	resolvedNoReply, err := repo.ListByCompany(ctx, 1, domain.AlertFilter{Resolved: domain.AlertResolvedTrue, Type: &noReplyType})
	if err != nil || len(resolvedNoReply) != 1 || resolvedNoReply[0].ID != first {
		t.Fatalf("ListByCompany(resolved=true, type=no_reply): %+v, %v", resolvedNoReply, err)
	}
	if err := repo.Resolve(ctx, 1, second); err != nil {
		t.Fatal(err)
	}
	resolvedAll, err := repo.ListByCompany(ctx, 1, domain.AlertFilter{Resolved: domain.AlertResolvedTrue})
	if err != nil || len(resolvedAll) != 2 || resolvedAll[0].ID != second || resolvedAll[1].ID != first {
		t.Fatalf("ListByCompany(resolved=true) sort order: %+v, %v", resolvedAll, err)
	}
	alerts, err = repo.ListActiveByCompany(ctx, 1)
	if err != nil || alerts == nil || len(alerts) != 0 {
		t.Fatalf("expected empty active feed: %+v, %v", alerts, err)
	}
	alerts, err = repo.ListActiveByCompany(ctx, 2)
	if err != nil || len(alerts) != 1 || alerts[0].ID != otherCompany {
		t.Fatalf("another company's alert was modified: %+v, %v", alerts, err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO alerts (company_id, chat_id, type) VALUES (1, 10, 'unsupported')"); err == nil {
		t.Fatal("database accepted an unsupported alert type")
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO alerts (company_id, chat_id, type) VALUES (1, 0, 'urgent')"); err == nil {
		t.Fatal("database accepted a non-positive chat ID")
	}
	apply("000019_confirmed_personal_chats.down.sql")
	apply("000017_custom_alert_rules.down.sql")
	apply("000005_create_alerts.down.sql")
	var remainingTables int
	if err := db.GetContext(ctx, &remainingTables, "SELECT count(*) FROM information_schema.tables WHERE table_schema = $1 AND table_name = 'alerts'", schema); err != nil || remainingTables != 0 {
		t.Fatalf("down migration did not remove alerts: %d, %v", remainingTables, err)
	}
}

func TestAlertStorage_DeduplicationAndNoReplyQueries(t *testing.T) {
	db, mock := setupMockDB(t)
	defer db.Close()
	storage := postgres.NewAlertStorage(db)
	ctx := context.Background()

	t.Run("Create locks scoped account and returns 0 on active duplicate", func(t *testing.T) {
		var capturedQuery string
		mock.queryHandler = func(query string, args []driver.Value) (driver.Rows, error) {
			if strings.Contains(query, "FOR SHARE OF a") {
				if len(args) != 2 || args[0] != int64(1) || args[1] != int64(10) {
					t.Fatalf("incorrect account scope: %v", args)
				}
				return &mockRows{cols: []string{"employee_id"}, vals: [][]driver.Value{{int64(1)}}}, nil
			}
			if strings.Contains(query, "FOR UPDATE") {
				return &mockRows{cols: []string{"id"}, vals: [][]driver.Value{{int64(10)}}}, nil
			}
			capturedQuery = query
			return &mockRows{cols: []string{"id"}, vals: [][]driver.Value{}}, nil
		}

		id, err := storage.Create(ctx, domain.Alert{
			CompanyID: 1,
			ChatID:    10,
			Type:      domain.AlertTypeNoReply,
			CreatedAt: time.Now().UTC(),
		})
		if err != nil {
			t.Fatalf("expected nil error on duplicate skip, got %v", err)
		}
		if id != 0 {
			t.Fatalf("expected id=0 when active duplicate skipped, got %d", id)
		}

		cleanQ := strings.ToLower(strings.Join(strings.Fields(capturedQuery), " "))
		if !strings.Contains(cleanQ, "on conflict (chat_id, type) where resolved_at is null and type <> 'custom' do nothing") {
			t.Errorf("Create query missing active deduplication check: %s", capturedQuery)
		}
	})

	t.Run("Create rejects chat outside the company", func(t *testing.T) {
		mock.queryHandler = func(query string, args []driver.Value) (driver.Rows, error) {
			if !strings.Contains(query, "FOR SHARE OF a") {
				t.Fatal("unexpected insert after missing chat")
			}
			return &mockRows{cols: []string{"employee_id"}}, nil
		}

		id, err := storage.Create(ctx, domain.Alert{
			CompanyID: 1,
			ChatID:    10,
			Type:      domain.AlertTypeComplaint,
			CreatedAt: time.Now().UTC(),
		})
		if !errors.Is(err, domain.ErrNotFound) || id != 0 {
			t.Fatalf("expected scoped missing chat error, got (%d, %v)", id, err)
		}
	})

	t.Run("ExistsActive queries unresolved alert by company_id, chat_id and type", func(t *testing.T) {
		var capturedQuery string
		var capturedArgs []driver.Value
		mock.queryHandler = func(query string, args []driver.Value) (driver.Rows, error) {
			capturedQuery = query
			capturedArgs = args
			return &mockRows{cols: []string{"exists"}, vals: [][]driver.Value{{true}}}, nil
		}

		exists, err := storage.ExistsActive(ctx, 1, 15, domain.AlertTypeUrgent)
		if err != nil || !exists {
			t.Fatalf("expected exists=true, err=nil; got %v, %v", exists, err)
		}
		cleanQ := strings.ToLower(strings.Join(strings.Fields(capturedQuery), " "))
		if !strings.Contains(cleanQ, "where al.company_id = $1 and al.chat_id = $2 and al.type = $3 and al.resolved_at is null") {
			t.Errorf("ExistsActive query mismatch: %s", capturedQuery)
		}
		if len(capturedArgs) != 4 || capturedArgs[0] != int64(1) || capturedArgs[1] != int64(15) || capturedArgs[2] != string(domain.AlertTypeUrgent) || capturedArgs[3] != nil {
			t.Errorf("unexpected ExistsActive args: %#v", capturedArgs)
		}
	})

	t.Run("FindExpiredNoReplyChats joins companies and excludes active no_reply alerts", func(t *testing.T) {
		var capturedQuery string
		var capturedArgs []driver.Value
		mock.queryHandler = func(query string, args []driver.Value) (driver.Rows, error) {
			capturedQuery = query
			capturedArgs = args
			return &mockRows{
				cols: []string{"company_id", "chat_id"},
				vals: [][]driver.Value{{int64(2), int64(44)}},
			}, nil
		}

		chats, err := storage.FindExpiredNoReplyChats(ctx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(chats) != 1 || chats[0].CompanyID != 2 || chats[0].ChatID != 44 {
			t.Fatalf("unexpected result: %+v", chats)
		}
		cleanQ := strings.ToLower(strings.Join(strings.Fields(capturedQuery), " "))
		if !strings.Contains(cleanQ, "c.awaiting_reply_since is not null") ||
			!strings.Contains(cleanQ, "(comp.no_reply_threshold / 1000000000.0) * interval '1 second'") ||
			!strings.Contains(cleanQ, "al.chat_id = c.id and al.type = $1 and al.resolved_at is null") {
			t.Errorf("FindExpiredNoReplyChats query mismatch: %s", capturedQuery)
		}
		if len(capturedArgs) != 1 || capturedArgs[0] != string(domain.AlertTypeNoReply) {
			t.Errorf("unexpected args: %#v", capturedArgs)
		}
	})

	t.Run("Create defaults zero CreatedAt to UTC now", func(t *testing.T) {
		var insertedArgs []driver.Value
		mock.queryHandler = func(query string, args []driver.Value) (driver.Rows, error) {
			if strings.Contains(query, "FOR SHARE OF a") {
				return &mockRows{cols: []string{"employee_id"}, vals: [][]driver.Value{{int64(1)}}}, nil
			}
			if strings.Contains(query, "FOR UPDATE") {
				return &mockRows{cols: []string{"id"}, vals: [][]driver.Value{{int64(10)}}}, nil
			}
			insertedArgs = args
			return &mockRows{cols: []string{"id"}, vals: [][]driver.Value{{int64(77)}}}, nil
		}

		before := time.Now().UTC().Add(-time.Second)
		id, err := storage.Create(ctx, domain.Alert{
			CompanyID: 1,
			ChatID:    10,
			Type:      domain.AlertTypeUrgent,
		})
		after := time.Now().UTC().Add(time.Second)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if id != 77 {
			t.Fatalf("expected id=77, got %d", id)
		}
		if len(insertedArgs) != 4 {
			t.Fatalf("expected 4 insert args, got %d", len(insertedArgs))
		}
		createdAt, ok := insertedArgs[3].(time.Time)
		if !ok || createdAt.IsZero() {
			t.Fatalf("expected non-zero CreatedAt timestamp, got %#v", insertedArgs[3])
		}
		if createdAt.Location() != time.UTC || createdAt.Before(before) || createdAt.After(after) {
			t.Fatalf("expected UTC CreatedAt in [%v, %v], got %v", before, after, createdAt)
		}
	})
}

func TestAlertStorage_ListByCompany(t *testing.T) {
	db, mock := setupMockDB(t)
	defer db.Close()
	storage := postgres.NewAlertStorage(db)
	ctx := context.Background()

	alertCols := []string{"id", "company_id", "chat_id", "type", "created_at", "resolved_at"}
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	t.Run("default empty resolved filters active alerts and returns non-nil empty slice", func(t *testing.T) {
		var capturedQuery string
		var capturedArgs []driver.Value
		mock.queryHandler = func(query string, args []driver.Value) (driver.Rows, error) {
			capturedQuery = query
			capturedArgs = args
			return &mockRows{cols: alertCols, vals: [][]driver.Value{}}, nil
		}

		alerts, err := storage.ListByCompany(ctx, 1, domain.AlertFilter{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if alerts == nil || len(alerts) != 0 {
			t.Fatalf("expected non-nil empty slice, got %#v", alerts)
		}
		cleanQ := strings.ToLower(strings.Join(strings.Fields(capturedQuery), " "))
		for _, clause := range []string{
			"from alerts al join chats c on c.id = al.chat_id join accounts a on a.id = c.account_id and a.company_id = al.company_id",
			"where al.company_id = $1 and ($2::bigint is null or (a.employee_id = $2 and al.type <> 'personal_chat'))",
			"and al.resolved_at is null",
			"order by al.created_at desc, al.id desc",
		} {
			if !strings.Contains(cleanQ, clause) {
				t.Errorf("query missing clause %q:\n%s", clause, capturedQuery)
			}
		}
		if len(capturedArgs) != 2 || capturedArgs[0] != int64(1) || capturedArgs[1] != nil {
			t.Errorf("unexpected args: %#v", capturedArgs)
		}
	})

	t.Run("resolved=true filters non-null resolved_at and orders by resolved_at DESC", func(t *testing.T) {
		var capturedQuery string
		var capturedArgs []driver.Value
		mock.queryHandler = func(query string, args []driver.Value) (driver.Rows, error) {
			capturedQuery = query
			capturedArgs = args
			return &mockRows{
				cols: alertCols,
				vals: [][]driver.Value{{int64(9), int64(2), int64(30), "urgent", now.Add(-time.Hour), now}},
			}, nil
		}

		alerts, err := storage.ListByCompany(ctx, 2, domain.AlertFilter{Resolved: domain.AlertResolvedTrue})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(alerts) != 1 || alerts[0].ID != 9 || alerts[0].ResolvedAt == nil {
			t.Fatalf("unexpected alerts: %+v", alerts)
		}
		cleanQ := strings.ToLower(strings.Join(strings.Fields(capturedQuery), " "))
		if !strings.Contains(cleanQ, "and al.resolved_at is not null") ||
			!strings.Contains(cleanQ, "order by al.resolved_at desc, al.id desc") {
			t.Errorf("unexpected resolved=true query:\n%s", capturedQuery)
		}
		if len(capturedArgs) != 2 || capturedArgs[0] != int64(2) || capturedArgs[1] != nil {
			t.Errorf("unexpected args: %#v", capturedArgs)
		}
	})

	t.Run("resolved=all with type and manager claims scopes by employee_id and alert type", func(t *testing.T) {
		var capturedQuery string
		var capturedArgs []driver.Value
		mock.queryHandler = func(query string, args []driver.Value) (driver.Rows, error) {
			capturedQuery = query
			capturedArgs = args
			return &mockRows{cols: alertCols, vals: [][]driver.Value{}}, nil
		}

		empID := int64(42)
		mgrCtx := domain.WithAuthClaims(ctx, domain.AuthClaims{
			UserID:     10,
			CompanyID:  5,
			Role:       domain.RoleManager,
			EmployeeID: &empID,
		})
		alertType := domain.AlertTypeComplaint

		_, err := storage.ListByCompany(mgrCtx, 5, domain.AlertFilter{
			Resolved: domain.AlertResolvedAll,
			Type:     &alertType,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		cleanQ := strings.ToLower(strings.Join(strings.Fields(capturedQuery), " "))
		if strings.Contains(cleanQ, "al.resolved_at is null") || strings.Contains(cleanQ, "al.resolved_at is not null") {
			t.Errorf("resolved=all should not filter by resolved_at:\n%s", capturedQuery)
		}
		if !strings.Contains(cleanQ, "and al.type = $3") || !strings.Contains(cleanQ, "order by al.created_at desc, al.id desc") {
			t.Errorf("unexpected resolved=all + type query:\n%s", capturedQuery)
		}
		if len(capturedArgs) != 3 || capturedArgs[0] != int64(5) || capturedArgs[1] != int64(42) || capturedArgs[2] != "complaint" {
			t.Errorf("unexpected args: %#v", capturedArgs)
		}
	})

	t.Run("invalid resolved filter returns domain.ErrValidation", func(t *testing.T) {
		called := false
		mock.queryHandler = func(query string, args []driver.Value) (driver.Rows, error) {
			called = true
			return nil, errors.New("unexpected query")
		}

		_, err := storage.ListByCompany(ctx, 1, domain.AlertFilter{Resolved: "invalid"})
		if !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("expected domain.ErrValidation, got %v", err)
		}
		if called {
			t.Fatal("expected db not to be called for invalid resolved filter")
		}
	})

	t.Run("cross-company manager claims returns domain.ErrForbidden", func(t *testing.T) {
		empID := int64(42)
		mgrCtx := domain.WithAuthClaims(ctx, domain.AuthClaims{
			UserID:     10,
			CompanyID:  99,
			Role:       domain.RoleManager,
			EmployeeID: &empID,
		})
		_, err := storage.ListByCompany(mgrCtx, 5, domain.AlertFilter{})
		if !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("expected domain.ErrForbidden, got %v", err)
		}
	})
}
