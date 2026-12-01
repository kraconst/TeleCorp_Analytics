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

func normalizeConnectQuery(query string) string {
	return strings.ToLower(strings.Join(strings.Fields(query), " "))
}

func TestAccountStorageDisconnectQueryAndScope(t *testing.T) {
	db, mock := setupMockDB(t)
	t.Cleanup(func() { db.Close() })
	previous := mock.queryHandler
	t.Cleanup(func() { mock.queryHandler = previous })
	storage := postgres.NewAccountStorage(db)
	const companyID, accountID int64 = 7, 42
	var calls int

	mock.queryHandler = func(query string, args []driver.Value) (driver.Rows, error) {
		calls++
		query = normalizeConnectQuery(query)
		const want = "update accounts set session = null, status = 'disconnected' where company_id = $1 and id = $2 returning id"
		if query != want {
			t.Fatalf("unexpected disconnect query: %s", query)
		}
		if len(args) != 2 || args[1] != accountID {
			t.Fatalf("disconnect query args lack the account scope: %v", args)
		}
		rows := &mockRows{cols: []string{"id"}}
		if args[0] == companyID {
			rows.vals = [][]driver.Value{{accountID}}
		}
		return rows, nil
	}

	owner := domain.WithAuthClaims(context.Background(), domain.AuthClaims{UserID: 1, CompanyID: companyID, Role: domain.RoleOwner})
	if err := storage.Disconnect(owner, companyID, accountID); err != nil {
		t.Fatalf("owner disconnect: %v", err)
	}
	if err := storage.Disconnect(context.Background(), companyID, accountID); err != nil {
		t.Fatalf("internal caller disconnect: %v", err)
	}
	if err := storage.Disconnect(context.Background(), companyID+1, accountID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("zero rows: got %v, want ErrNotFound", err)
	}
	if calls != 3 {
		t.Fatalf("expected 3 disconnect queries, got %d", calls)
	}

	employeeID := int64(5)
	manager := domain.WithAuthClaims(context.Background(), domain.AuthClaims{UserID: 2, CompanyID: companyID, Role: domain.RoleManager, EmployeeID: &employeeID})
	if err := storage.Disconnect(manager, companyID, accountID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("manager disconnect: got %v, want ErrForbidden", err)
	}
	for _, ids := range [][2]int64{{0, accountID}, {companyID, 0}, {-1, accountID}, {companyID, -1}} {
		if err := storage.Disconnect(owner, ids[0], ids[1]); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("invalid IDs %v: got %v, want ErrValidation", ids, err)
		}
	}
	if calls != 3 {
		t.Fatalf("rejected disconnect reached PostgreSQL: got %d calls, want 3", calls)
	}
}

func TestAccountStorageLoadTelegramEnrollmentSelectsStatus(t *testing.T) {
	db, mock := setupMockDB(t)
	t.Cleanup(func() { db.Close() })
	previous := mock.queryHandler
	t.Cleanup(func() { mock.queryHandler = previous })
	storage := postgres.NewAccountStorage(db)
	const companyID, accountID int64 = 7, 42

	mock.queryHandler = func(query string, args []driver.Value) (driver.Rows, error) {
		query = normalizeConnectQuery(query)
		const want = "select id, company_id, phone, telegram_user_id, status from accounts where company_id = $1 and id = $2"
		if query != want {
			t.Fatalf("unexpected enrollment query: %s", query)
		}
		if len(args) != 2 || args[1] != accountID {
			t.Fatalf("enrollment query args lack the account scope: %v", args)
		}
		rows := &mockRows{cols: []string{"id", "company_id", "phone", "telegram_user_id", "status"}}
		if args[0] == companyID {
			rows.vals = [][]driver.Value{{accountID, companyID, "+10000000042", int64(555), "disconnected"}}
		}
		return rows, nil
	}

	account, err := storage.LoadTelegramEnrollment(context.Background(), companyID, accountID)
	if err != nil {
		t.Fatalf("load enrollment: %v", err)
	}
	if account.ID != accountID || account.CompanyID != companyID || account.Phone != "+10000000042" ||
		account.TelegramUserID != 555 || account.Status != domain.StatusDisconnected || account.Session != nil {
		t.Fatalf("unexpected enrollment mapping: %+v", account)
	}
	if _, err := storage.LoadTelegramEnrollment(context.Background(), companyID+1, accountID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-company enrollment: got %v, want ErrNotFound", err)
	}
}

type connectAccountState struct {
	SessionNull    bool   `db:"session_null"`
	Status         string `db:"status"`
	TelegramUserID int64  `db:"telegram_user_id"`
	Phone          string `db:"phone"`
}

type connectHistoryCounts struct {
	Chats       int `db:"chats"`
	Messages    int `db:"messages"`
	Contacts    int `db:"contacts"`
	Alerts      int `db:"alerts"`
	Summaries   int `db:"summaries"`
	DailyStats  int `db:"daily_stats"`
	Assignments int `db:"assignments"`
}

func TestAccountStorageDisconnectPostgres(t *testing.T) {
	ctx, db := newAccountConnectTestDB(t)
	storage := postgres.NewAccountStorage(db)

	state := func(accountID int64) connectAccountState {
		t.Helper()
		var s connectAccountState
		const query = `SELECT session IS NULL AS session_null, status, telegram_user_id, phone FROM accounts WHERE id = $1`
		if err := db.GetContext(ctx, &s, query, accountID); err != nil {
			t.Fatalf("read account %d: %v", accountID, err)
		}
		return s
	}
	history := func() connectHistoryCounts {
		t.Helper()
		var c connectHistoryCounts
		const query = `
			SELECT
				(SELECT count(*) FROM chats WHERE account_id = 10) AS chats,
				(SELECT count(*) FROM messages m JOIN chats c ON c.id = m.chat_id WHERE c.account_id = 10) AS messages,
				(SELECT count(*) FROM contacts WHERE company_id = 1) AS contacts,
				(SELECT count(*) FROM alerts WHERE company_id = 1) AS alerts,
				(SELECT count(*) FROM chat_summaries s JOIN chats c ON c.id = s.chat_id WHERE c.account_id = 10) AS summaries,
				(SELECT count(*) FROM account_daily_stats WHERE account_id = 10) AS daily_stats,
				(SELECT count(*) FROM account_assignments WHERE account_id = 10) AS assignments
		`
		if err := db.GetContext(ctx, &c, query); err != nil {
			t.Fatalf("count account history: %v", err)
		}
		return c
	}

	active := connectAccountState{SessionNull: false, Status: "active", TelegramUserID: 555, Phone: "+10000000010"}
	foreign := connectAccountState{SessionNull: false, Status: "active", TelegramUserID: 777, Phone: "+10000000020"}
	disconnected := connectAccountState{SessionNull: true, Status: "disconnected", TelegramUserID: 555, Phone: "+10000000010"}

	owner := domain.WithAuthClaims(ctx, domain.AuthClaims{UserID: 1, CompanyID: 1, Role: domain.RoleOwner})
	enrollment, err := storage.LoadTelegramEnrollment(owner, 1, 10)
	if err != nil || enrollment.ID != 10 || enrollment.CompanyID != 1 || enrollment.Phone != "+10000000010" ||
		enrollment.TelegramUserID != 555 || enrollment.Status != domain.StatusActive || enrollment.Session != nil {
		t.Fatalf("load enrollment before disconnect: %+v, %v", enrollment, err)
	}

	before := history()
	if before.Chats == 0 || before.Messages == 0 || before.Contacts == 0 || before.Alerts == 0 ||
		before.Summaries == 0 || before.DailyStats == 0 || before.Assignments == 0 {
		t.Fatalf("fixtures did not seed account history: %+v", before)
	}

	employeeID := int64(1)
	manager := domain.WithAuthClaims(ctx, domain.AuthClaims{UserID: 2, CompanyID: 1, Role: domain.RoleManager, EmployeeID: &employeeID})
	if err := storage.Disconnect(manager, 1, 10); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("manager disconnect: got %v, want ErrForbidden", err)
	}
	if got := state(10); got != active {
		t.Fatalf("manager disconnect changed the account: %+v", got)
	}

	if err := storage.Disconnect(owner, 1, 20); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign company disconnect: got %v, want ErrNotFound", err)
	}
	if err := storage.Disconnect(ctx, 1, 20); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("internal foreign company disconnect: got %v, want ErrNotFound", err)
	}
	if got := state(20); got != foreign {
		t.Fatalf("foreign company account changed: %+v", got)
	}
	if err := storage.Disconnect(owner, 1, 999999); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing account disconnect: got %v, want ErrNotFound", err)
	}

	if err := storage.Disconnect(owner, 1, 10); err != nil {
		t.Fatalf("owner disconnect: %v", err)
	}
	if got := state(10); got != disconnected {
		t.Fatalf("account after disconnect: %+v", got)
	}
	if after := history(); after != before {
		t.Fatalf("disconnect changed account history: before %+v, after %+v", before, after)
	}

	if err := storage.Disconnect(owner, 1, 10); err != nil {
		t.Fatalf("repeat disconnect: %v", err)
	}
	if got := state(10); got != disconnected {
		t.Fatalf("account after repeat disconnect: %+v", got)
	}
	if after := history(); after != before {
		t.Fatalf("repeat disconnect changed account history: before %+v, after %+v", before, after)
	}
	if got := state(20); got != foreign {
		t.Fatalf("foreign company account changed after disconnect: %+v", got)
	}

	enrollment, err = storage.LoadTelegramEnrollment(owner, 1, 10)
	if err != nil || enrollment.Status != domain.StatusDisconnected || enrollment.TelegramUserID != 555 || enrollment.Session != nil {
		t.Fatalf("load enrollment after disconnect: %+v, %v", enrollment, err)
	}
	if _, err := storage.LoadTelegramEnrollment(owner, 1, 20); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign company enrollment: got %v, want ErrNotFound", err)
	}
}

func newAccountConnectTestDB(t *testing.T) (context.Context, *sqlx.DB) {
	t.Helper()
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set TEST_POSTGRES_DSN to run PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	admin, err := sqlx.ConnectContext(ctx, "pgx", dsn)
	if err != nil {
		t.Fatal("could not connect to test PostgreSQL")
	}
	t.Cleanup(func() { admin.Close() })
	schema := fmt.Sprintf("account_connect_test_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create test schema: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := admin.ExecContext(cleanupCtx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("remove test schema: %v", err)
		}
	})
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("could not parse test PostgreSQL connection settings")
	}
	cfg.RuntimeParams["search_path"] = schema
	db := sqlx.NewDb(stdlib.OpenDB(*cfg), "pgx")
	t.Cleanup(func() { db.Close() })
	for _, migration := range []string{
		"000001_init_schema.up.sql",
		"000002_create_messages.up.sql",
		"000003_create_contacts_and_chats.up.sql",
		"000004_create_account_daily_stats.up.sql",
		"000005_create_alerts.up.sql",
		"000006_create_chat_summaries_and_fks.up.sql",
		"000008_account_constraints_and_assignments.up.sql",
		"000009_unique_active_alerts.up.sql",
	} {
		content, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", migration))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, string(content)); err != nil {
			t.Fatalf("apply %s: %v", migration, err)
		}
	}
	const fixtures = `
		INSERT INTO companies (id, name) VALUES (1, 'First'), (2, 'Second');
		INSERT INTO employees (id, company_id, name) VALUES (1, 1, 'First employee'), (2, 2, 'Second employee');
		INSERT INTO accounts (id, company_id, employee_id, phone, telegram_user_id, status, session) VALUES
			(10, 1, 1, '+10000000010', 555, 'active', decode('0102', 'hex')),
			(20, 2, 2, '+10000000020', 777, 'active', decode('03', 'hex'));
		INSERT INTO account_assignments (account_id, employee_id) VALUES (10, 1), (20, 2);
		INSERT INTO contacts (id, company_id, telegram_user_id, name) VALUES (100, 1, 9001, 'Client'), (200, 2, 9002, 'Other client');
		INSERT INTO chats (id, account_id, contact_id) VALUES (1000, 10, 100), (2000, 20, 200);
		INSERT INTO messages (chat_id, telegram_message_id, direction, text) VALUES
			(1000, 1, 'in', 'hello'), (1000, 2, 'out', 'hi'), (2000, 1, 'in', 'other');
		INSERT INTO alerts (company_id, chat_id, type) VALUES (1, 1000, 'no_reply'), (2, 2000, 'urgent');
		INSERT INTO chat_summaries (chat_id, topic) VALUES (1000, 'topic');
		INSERT INTO account_daily_stats (account_id, day, messages_in, messages_out) VALUES (10, DATE '2026-11-30', 1, 1);
	`
	if _, err := db.ExecContext(ctx, fixtures); err != nil {
		t.Fatalf("seed test schema: %v", err)
	}
	return ctx, db
}
