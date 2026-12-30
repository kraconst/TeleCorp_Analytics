package postgres_test

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
)

func searchClaims(ctx context.Context, companyID int64, role domain.UserRole, employeeID int64) context.Context {
	claims := domain.AuthClaims{CompanyID: companyID, UserID: 1, Role: role}
	if employeeID > 0 {
		claims.EmployeeID = &employeeID
	}
	return domain.WithAuthClaims(ctx, claims)
}

// TestSearchStorageRejectsWithoutQuery checks validation, RBAC and empty-input
// shortcuts. The storage has no DB handle, so any issued query would panic.
func TestSearchStorageRejectsWithoutQuery(t *testing.T) {
	ctx := context.Background()
	repo := postgres.NewSearchStorage(nil)
	manager := searchClaims(ctx, 1, domain.RoleManager, 5)
	otherOwner := searchClaims(ctx, 2, domain.RoleOwner, 0)

	if _, err := repo.ClaimOutboxBatch(ctx, 0, time.Minute); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("zero claim limit: %v", err)
	}
	if _, err := repo.ClaimOutboxBatch(ctx, -1, time.Minute); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("negative claim limit: %v", err)
	}
	if _, err := repo.ClaimOutboxBatch(ctx, 10, 0); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("zero lease: %v", err)
	}
	if docs, err := repo.LoadSearchDocuments(ctx, nil); err != nil || docs == nil || len(docs) != 0 {
		t.Fatalf("empty document load: %#v, %v", docs, err)
	}
	if err := repo.CompleteOutbox(ctx, nil); err != nil {
		t.Fatalf("empty complete: %v", err)
	}
	if err := repo.FailOutbox(ctx, []int64{}, "reason"); err != nil {
		t.Fatalf("empty fail: %v", err)
	}
	if _, err := repo.EnqueueCompanyMessages(ctx, 0); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("enqueue without company: %v", err)
	}
	if _, err := repo.EnqueueCompanyMessages(manager, 1); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("manager reindex: %v", err)
	}
	if _, err := repo.EnqueueCompanyMessages(otherOwner, 1); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("foreign owner reindex: %v", err)
	}
	if _, err := repo.LoadMessagesForSearch(ctx, 0, []int64{1}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("load without company: %v", err)
	}
	if _, err := repo.LoadMessagesForSearch(otherOwner, 1, []int64{1}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("load for foreign company: %v", err)
	}
	if items, err := repo.LoadMessagesForSearch(manager, 1, nil); err != nil || items == nil || len(items) != 0 {
		t.Fatalf("empty message load: %#v, %v", items, err)
	}
	if _, err := repo.SearchMessagesFallback(ctx, 0, domain.MessageSearchQuery{Query: "x"}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("fallback without company: %v", err)
	}
	if _, err := repo.SearchMessagesFallback(ctx, 1, domain.MessageSearchQuery{Query: " \t "}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("fallback with blank query: %v", err)
	}
	if _, err := repo.SearchMessagesFallback(otherOwner, 1, domain.MessageSearchQuery{Query: "x"}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("fallback for foreign company: %v", err)
	}
}

func normalizeSearchQuery(query string) string {
	return strings.ToLower(strings.Join(strings.Fields(query), " "))
}

// TestSearchStorageQueriesWithMockDriver checks the generated SQL and arguments
// without PostgreSQL.
func TestSearchStorageQueriesWithMockDriver(t *testing.T) {
	db, mock := setupMockDB(t)
	defer db.Close()
	t.Cleanup(func() {
		mock.queryHandler = nil
		mock.execHandler = nil
	})
	repo := postgres.NewSearchStorage(db)
	ctx := context.Background()

	t.Run("fallback applies manager scope, escaped pattern and filters", func(t *testing.T) {
		var query string
		var args []driver.Value
		sentAt := time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
		mock.queryHandler = func(q string, a []driver.Value) (driver.Rows, error) {
			query, args = q, a
			return &mockRows{
				cols: []string{"chat_id", "message_id", "account_id", "contact_name", "snippet", "sent_at"},
				vals: [][]driver.Value{{int64(4), int64(40), int64(3), "Client", "full text", sentAt}},
			}, nil
		}
		ignored, accountID, chatID := int64(9), int64(3), int64(4)
		from := time.Date(2026, 12, 1, 15, 0, 0, 0, time.FixedZone("MSK", 3*60*60))
		to := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
		items, err := repo.SearchMessagesFallback(searchClaims(ctx, 7, domain.RoleManager, 5), 7, domain.MessageSearchQuery{
			Query: "  50%_x\\ ", EmployeeID: &ignored, AccountID: &accountID, ChatID: &chatID, From: &from, To: &to,
		})
		if err != nil {
			t.Fatalf("fallback: %v", err)
		}
		want := []domain.MessageSearchItem{{ChatID: 4, MessageID: 40, AccountID: 3, ContactName: "Client", Snippet: "full text", SentAt: sentAt}}
		if !reflect.DeepEqual(items, want) {
			t.Fatalf("items = %+v, want %+v", items, want)
		}
		clean := normalizeSearchQuery(query)
		for _, fragment := range []string{
			"left join contacts ct on ct.id = c.contact_id and ct.company_id = a.company_id",
			"where a.company_id = $1 and m.text ilike $2 escape '\\'",
			"and a.employee_id = $3 and c.account_id = $4 and m.chat_id = $5",
			"and m.sent_at >= $6 and m.sent_at < $7",
			"order by m.sent_at desc, m.id desc limit $8",
		} {
			if !strings.Contains(clean, fragment) {
				t.Errorf("query is missing %q: %s", fragment, clean)
			}
		}
		wantArgs := []driver.Value{
			int64(7), `%50\%\_x\\%`, int64(5), int64(3), int64(4),
			time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC),
			int64(domain.DefaultSearchLimit),
		}
		if !reflect.DeepEqual(args, wantArgs) {
			t.Fatalf("args = %#v, want %#v", args, wantArgs)
		}
	})

	t.Run("fallback for owner has no employee filter and keeps limit", func(t *testing.T) {
		var query string
		var args []driver.Value
		mock.queryHandler = func(q string, a []driver.Value) (driver.Rows, error) {
			query, args = q, a
			return &mockRows{cols: []string{"chat_id", "message_id", "account_id", "contact_name", "snippet", "sent_at"}}, nil
		}
		items, err := repo.SearchMessagesFallback(searchClaims(ctx, 7, domain.RoleOwner, 0), 7, domain.MessageSearchQuery{Query: "invoice", Limit: 3})
		if err != nil || items == nil || len(items) != 0 {
			t.Fatalf("empty fallback result: %#v, %v", items, err)
		}
		if clean := normalizeSearchQuery(query); strings.Contains(clean, "employee_id") || !strings.Contains(clean, "limit $3") {
			t.Fatalf("unexpected owner query: %s", clean)
		}
		if want := []driver.Value{int64(7), "%invoice%", int64(3)}; !reflect.DeepEqual(args, want) {
			t.Fatalf("args = %#v, want %#v", args, want)
		}
	})

	t.Run("enqueue is company scoped and idempotent", func(t *testing.T) {
		var query string
		var args []driver.Value
		mock.execHandler = func(q string, a []driver.Value) (driver.Result, error) {
			query, args = q, a
			return mockResult{rowsAffected: 12}, nil
		}
		queued, err := repo.EnqueueCompanyMessages(searchClaims(ctx, 7, domain.RoleOwner, 0), 7)
		if err != nil || queued != 12 {
			t.Fatalf("enqueue: %d, %v", queued, err)
		}
		clean := normalizeSearchQuery(query)
		for _, fragment := range []string{
			"insert into search_index_outbox (company_id, message_id) select a.company_id, m.id",
			"where a.company_id = $1",
			"on conflict (message_id) do update set id = excluded.id, attempts = 0, next_retry_at = now(), last_error = null",
		} {
			if !strings.Contains(clean, fragment) {
				t.Errorf("query is missing %q: %s", fragment, clean)
			}
		}
		if want := []driver.Value{int64(7)}; !reflect.DeepEqual(args, want) {
			t.Fatalf("args = %#v, want %#v", args, want)
		}
	})

	t.Run("claim leases rows with skip locked", func(t *testing.T) {
		var query string
		var args []driver.Value
		mock.queryHandler = func(q string, a []driver.Value) (driver.Rows, error) {
			query, args = q, a
			return &mockRows{
				cols: []string{"id", "company_id", "message_id", "attempts"},
				vals: [][]driver.Value{{int64(1), int64(7), int64(70), int64(2)}},
			}, nil
		}
		events, err := repo.ClaimOutboxBatch(ctx, 50, 2*time.Minute)
		if err != nil || !reflect.DeepEqual(events, []domain.SearchOutboxEvent{{ID: 1, CompanyID: 7, MessageID: 70, Attempts: 2}}) {
			t.Fatalf("claim: %+v, %v", events, err)
		}
		clean := normalizeSearchQuery(query)
		for _, fragment := range []string{"where next_retry_at <= now()", "order by (attempts > 0), next_retry_at, id limit $1 for update skip locked", "set id = default, next_retry_at = now() + $2::bigint * interval '1 microsecond'"} {
			if !strings.Contains(clean, fragment) {
				t.Errorf("query is missing %q: %s", fragment, clean)
			}
		}
		if want := []driver.Value{int64(50), (2 * time.Minute).Microseconds()}; !reflect.DeepEqual(args, want) {
			t.Fatalf("args = %#v, want %#v", args, want)
		}
	})
}

func TestSearchOutboxMigrationUpDownUpPostgres(t *testing.T) {
	ctx, tx := migrationTestTransaction(t)
	createMigrationTestSchema(t, ctx, tx, "search_outbox")
	for _, name := range []string{
		"000001_init_schema.up.sql",
		"000002_create_messages.up.sql",
		"000003_create_contacts_and_chats.up.sql",
	} {
		applyMigrationFile(t, ctx, tx, name)
	}
	assertOutboxSchema := func(t *testing.T, exists bool) {
		t.Helper()
		var table *string
		if err := tx.GetContext(ctx, &table, `SELECT to_regclass('search_index_outbox')::text`); err != nil {
			t.Fatal(err)
		}
		if (table != nil) != exists {
			t.Fatalf("search_index_outbox exists = %t, want %t", table != nil, exists)
		}
		var indexes, constraints int
		if err := tx.GetContext(ctx, &indexes, `SELECT COUNT(*) FROM pg_indexes WHERE schemaname = current_schema()
			AND indexname IN ('idx_search_outbox_pending', 'idx_search_outbox_company')`); err != nil {
			t.Fatal(err)
		}
		if err := tx.GetContext(ctx, &constraints, `SELECT COUNT(*) FROM pg_constraint c JOIN pg_namespace n ON n.oid = c.connamespace
			WHERE n.nspname = current_schema() AND c.conname IN ('uq_search_index_outbox_message_id', 'chk_search_index_outbox_attempts')`); err != nil {
			t.Fatal(err)
		}
		want := 0
		if exists {
			want = 2
		}
		if indexes != want || constraints != want {
			t.Fatalf("outbox indexes = %d, constraints = %d, want %d each", indexes, constraints, want)
		}
	}
	applyMigrationFile(t, ctx, tx, "000019_message_search_outbox.up.sql")
	assertOutboxSchema(t, true)
	applyMigrationFile(t, ctx, tx, "000019_message_search_outbox.up.sql")
	assertOutboxSchema(t, true)
	applyMigrationFile(t, ctx, tx, "000019_message_search_outbox.down.sql")
	assertOutboxSchema(t, false)
	applyMigrationFile(t, ctx, tx, "000019_message_search_outbox.down.sql")
	assertOutboxSchema(t, false)
	applyMigrationFile(t, ctx, tx, "000019_message_search_outbox.up.sql")
	assertOutboxSchema(t, true)
}

type searchFixture struct {
	ctx                    context.Context
	db                     *sqlx.DB
	repo                   *postgres.SearchStorage
	owner, anna, boris     context.Context
	otherOwner             context.Context
	a1, a2, a3, b1, c1     int64
	a1Sent, a2Sent, b1Sent time.Time
}

const (
	searchCompanyA  = int64(101)
	searchCompanyB  = int64(102)
	searchAnna      = int64(201)
	searchBoris     = int64(202)
	searchAccountA  = int64(301)
	searchAccountB  = int64(302)
	searchAccountC  = int64(303)
	searchChatA     = int64(501)
	searchChatB     = int64(502)
	searchChatC     = int64(503)
	searchContactA  = "Client A"
	searchMissingID = int64(999999999)
)

func newSearchTestDB(t *testing.T) searchFixture {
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
	schema := fmt.Sprintf("search_test_%d", time.Now().UnixNano())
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
	latestMsgApplyMigrations(ctx, t, db)

	const fixtures = `
		INSERT INTO companies (id, name) VALUES (101, 'Search A'), (102, 'Search B');
		INSERT INTO employees (id, company_id, name, is_active) VALUES
			(201, 101, 'Anna', true), (202, 101, 'Boris', true), (203, 102, 'Eve', true);
		INSERT INTO accounts (id, company_id, employee_id, phone, status) VALUES
			(301, 101, 201, '+9101', 'active'), (302, 101, 202, '+9102', 'active'), (303, 102, 203, '+9201', 'active');
		INSERT INTO contacts (id, company_id, telegram_user_id, name) VALUES
			(401, 101, 9001, 'Client A'), (402, 101, 9002, 'Client B'), (403, 102, 9003, 'Client C');
		INSERT INTO chats (id, account_id, contact_id) VALUES (501, 301, 401), (502, 302, 402), (503, 303, 403);
	`
	if _, err := db.ExecContext(ctx, fixtures); err != nil {
		t.Fatalf("seed search fixtures: %v", err)
	}
	insertMessage := func(chatID, telegramID int64, text string, sentAt time.Time) int64 {
		t.Helper()
		var id int64
		const query = `INSERT INTO messages (chat_id, telegram_message_id, direction, text, sent_at) VALUES ($1, $2, 'in', $3, $4) RETURNING id`
		if err := db.GetContext(ctx, &id, query, chatID, telegramID, text, sentAt); err != nil {
			t.Fatalf("seed message: %v", err)
		}
		return id
	}
	f := searchFixture{
		ctx:        ctx,
		db:         db,
		repo:       postgres.NewSearchStorage(db),
		owner:      searchClaims(ctx, searchCompanyA, domain.RoleOwner, 0),
		anna:       searchClaims(ctx, searchCompanyA, domain.RoleManager, searchAnna),
		boris:      searchClaims(ctx, searchCompanyA, domain.RoleManager, searchBoris),
		otherOwner: searchClaims(ctx, searchCompanyB, domain.RoleOwner, 0),
		a1Sent:     time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		a2Sent:     time.Date(2026, 12, 2, 23, 30, 0, 0, time.UTC),
		b1Sent:     time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC),
	}
	f.a1 = insertMessage(searchChatA, 1, "Contract draft: 50%_discount", f.a1Sent)
	f.a2 = insertMessage(searchChatA, 2, "contract signed", f.a2Sent)
	f.a3 = insertMessage(searchChatA, 3, "50 off, deal", time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC))
	f.b1 = insertMessage(searchChatB, 1, "CONTRACT for Boris", f.b1Sent)
	f.c1 = insertMessage(searchChatC, 1, "contract of another company", f.b1Sent)
	return f
}

func searchItemIDs(items []domain.MessageSearchItem) []int64 {
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.MessageID)
	}
	return ids
}

func assertSearchIDs(t *testing.T, label string, items []domain.MessageSearchItem, err error, want ...int64) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	if items == nil {
		t.Fatalf("%s: expected a non-nil slice", label)
	}
	if want == nil {
		want = []int64{}
	}
	if got := searchItemIDs(items); !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: message ids = %v, want %v", label, got, want)
	}
}

func TestSearchStorageCompanyAndManagerScopePostgres(t *testing.T) {
	f := newSearchTestDB(t)
	repo := f.repo
	day := func(d int) *time.Time {
		v := time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC)
		return &v
	}
	id := func(v int64) *int64 { return &v }

	t.Run("fallback isolates company and manager", func(t *testing.T) {
		q := domain.MessageSearchQuery{Query: "contract"}
		items, err := repo.SearchMessagesFallback(f.owner, searchCompanyA, q)
		assertSearchIDs(t, "owner", items, err, f.a2, f.b1, f.a1)
		want := domain.MessageSearchItem{ChatID: searchChatA, MessageID: f.a2, AccountID: searchAccountA, ContactName: searchContactA, Snippet: "contract signed", SentAt: f.a2Sent}
		if got := items[0]; got.ChatID != want.ChatID || got.AccountID != want.AccountID || got.ContactName != want.ContactName ||
			got.Snippet != want.Snippet || !got.SentAt.Equal(want.SentAt) || got.Score != 0 {
			t.Fatalf("item mapping = %+v, want %+v", got, want)
		}
		items, err = repo.SearchMessagesFallback(f.anna, searchCompanyA, q)
		assertSearchIDs(t, "anna", items, err, f.a2, f.a1)
		items, err = repo.SearchMessagesFallback(f.anna, searchCompanyA, domain.MessageSearchQuery{Query: "contract", EmployeeID: id(searchBoris)})
		assertSearchIDs(t, "anna asking for boris", items, err, f.a2, f.a1)
		items, err = repo.SearchMessagesFallback(f.anna, searchCompanyA, domain.MessageSearchQuery{Query: "contract", AccountID: id(searchAccountB)})
		assertSearchIDs(t, "anna asking for boris account", items, err)
		items, err = repo.SearchMessagesFallback(f.boris, searchCompanyA, q)
		assertSearchIDs(t, "boris", items, err, f.b1)
		items, err = repo.SearchMessagesFallback(f.otherOwner, searchCompanyB, q)
		assertSearchIDs(t, "other company owner", items, err, f.c1)
		if _, err := repo.SearchMessagesFallback(f.anna, searchCompanyB, q); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("manager in another company: %v", err)
		}
		items, err = repo.SearchMessagesFallback(f.owner, searchCompanyA, domain.MessageSearchQuery{Query: "nothing like this"})
		assertSearchIDs(t, "no match", items, err)
	})

	t.Run("fallback filters narrow the result", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			q    domain.MessageSearchQuery
			want []int64
		}{
			{"employee", domain.MessageSearchQuery{EmployeeID: id(searchBoris)}, []int64{f.b1}},
			{"own account", domain.MessageSearchQuery{AccountID: id(searchAccountA)}, []int64{f.a2, f.a1}},
			{"other manager account", domain.MessageSearchQuery{AccountID: id(searchAccountB)}, []int64{f.b1}},
			{"foreign account", domain.MessageSearchQuery{AccountID: id(searchAccountC)}, nil},
			{"chat", domain.MessageSearchQuery{ChatID: id(searchChatB)}, []int64{f.b1}},
			{"foreign chat", domain.MessageSearchQuery{ChatID: id(searchChatC)}, nil},
			{"single UTC day includes its end", domain.MessageSearchQuery{From: day(2), To: day(2)}, []int64{f.a2, f.b1}},
			{"from only", domain.MessageSearchQuery{From: day(2)}, []int64{f.a2, f.b1}},
			{"to only", domain.MessageSearchQuery{To: day(1)}, []int64{f.a1}},
			{"limit", domain.MessageSearchQuery{Limit: 1}, []int64{f.a2}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tc.q.Query = "contract"
				items, err := repo.SearchMessagesFallback(f.owner, searchCompanyA, tc.q)
				assertSearchIDs(t, tc.name, items, err, tc.want...)
			})
		}
	})

	t.Run("fallback escapes like wildcards", func(t *testing.T) {
		for _, query := range []string{"50%_d", "%", "_"} {
			items, err := repo.SearchMessagesFallback(f.owner, searchCompanyA, domain.MessageSearchQuery{Query: query})
			assertSearchIDs(t, query, items, err, f.a1)
		}
		items, err := repo.SearchMessagesFallback(f.owner, searchCompanyA, domain.MessageSearchQuery{Query: `\`})
		assertSearchIDs(t, "backslash", items, err)
	})

	t.Run("load messages keeps company and manager scope", func(t *testing.T) {
		ids := []int64{f.c1, f.b1, f.a1, searchMissingID, f.a1}
		items, err := repo.LoadMessagesForSearch(f.owner, searchCompanyA, ids)
		assertSearchIDs(t, "owner", items, err, f.a1, f.b1)
		if items[0].Snippet != "Contract draft: 50%_discount" || items[0].ContactName != searchContactA || items[0].ChatID != searchChatA ||
			items[0].AccountID != searchAccountA || !items[0].SentAt.Equal(f.a1Sent) {
			t.Fatalf("loaded item mapping: %+v", items[0])
		}
		items, err = repo.LoadMessagesForSearch(f.anna, searchCompanyA, ids)
		assertSearchIDs(t, "anna", items, err, f.a1)
		items, err = repo.LoadMessagesForSearch(f.boris, searchCompanyA, ids)
		assertSearchIDs(t, "boris", items, err, f.b1)
		items, err = repo.LoadMessagesForSearch(f.otherOwner, searchCompanyB, ids)
		assertSearchIDs(t, "other company owner", items, err, f.c1)
		items, err = repo.LoadMessagesForSearch(f.ctx, searchCompanyA, ids)
		assertSearchIDs(t, "internal caller", items, err, f.a1, f.b1)
	})

	t.Run("search documents come from PostgreSQL", func(t *testing.T) {
		docs, err := repo.LoadSearchDocuments(f.ctx, []int64{f.c1, searchMissingID, f.a1})
		if err != nil {
			t.Fatal(err)
		}
		if len(docs) != 2 {
			t.Fatalf("documents: %+v", docs)
		}
		first, second := docs[0], docs[1]
		if f.a1 > f.c1 {
			first, second = second, first
		}
		if first.MessageID != f.a1 || first.CompanyID != searchCompanyA || first.AccountID != searchAccountA || first.ChatID != searchChatA ||
			!first.SentAt.Equal(f.a1Sent) || first.Text != "Contract draft: 50%_discount" || first.Embedding != nil {
			t.Fatalf("company A document: %+v", first)
		}
		if second.MessageID != f.c1 || second.CompanyID != searchCompanyB || second.AccountID != searchAccountC || second.ChatID != searchChatC {
			t.Fatalf("company B document: %+v", second)
		}
	})

	t.Run("account transfer applies immediately", func(t *testing.T) {
		if err := postgres.NewAccountStorage(f.db).AssignEmployee(f.owner, searchCompanyA, searchAccountA, searchBoris); err != nil {
			t.Fatal(err)
		}
		ids := []int64{f.a1, f.a2, f.b1}
		items, err := repo.LoadMessagesForSearch(f.anna, searchCompanyA, ids)
		assertSearchIDs(t, "previous manager load", items, err)
		items, err = repo.SearchMessagesFallback(f.anna, searchCompanyA, domain.MessageSearchQuery{Query: "contract"})
		assertSearchIDs(t, "previous manager fallback", items, err)
		items, err = repo.LoadMessagesForSearch(f.boris, searchCompanyA, ids)
		assertSearchIDs(t, "new manager load", items, err, f.a1, f.a2, f.b1)
		items, err = repo.SearchMessagesFallback(f.boris, searchCompanyA, domain.MessageSearchQuery{Query: "contract"})
		assertSearchIDs(t, "new manager fallback", items, err, f.a2, f.b1, f.a1)
	})
}

func TestSearchOutboxPostgres(t *testing.T) {
	f := newSearchTestDB(t)
	ctx, db, repo := f.ctx, f.db, f.repo
	type outboxRow struct {
		ID        int64   `db:"id"`
		CompanyID int64   `db:"company_id"`
		MessageID int64   `db:"message_id"`
		Attempts  int     `db:"attempts"`
		LastError *string `db:"last_error"`
		DueIn     float64 `db:"due_in"`
	}
	readOutbox := func(t *testing.T) []outboxRow {
		t.Helper()
		rows := make([]outboxRow, 0)
		const query = `SELECT id, company_id, message_id, attempts, last_error,
			EXTRACT(EPOCH FROM next_retry_at - now())::double precision AS due_in
			FROM search_index_outbox ORDER BY message_id`
		if err := db.SelectContext(ctx, &rows, query); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	rowByID := func(t *testing.T, id int64) outboxRow {
		t.Helper()
		for _, row := range readOutbox(t) {
			if row.ID == id {
				return row
			}
		}
		t.Fatalf("outbox event %d not found", id)
		return outboxRow{}
	}
	pgCode := func(err error) string {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			return pgErr.Code
		}
		return ""
	}

	t.Run("reindex enqueues only own company and is idempotent", func(t *testing.T) {
		if _, err := repo.EnqueueCompanyMessages(f.anna, searchCompanyA); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("manager reindex: %v", err)
		}
		if _, err := repo.EnqueueCompanyMessages(f.otherOwner, searchCompanyA); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("foreign owner reindex: %v", err)
		}
		if rows := readOutbox(t); len(rows) != 0 {
			t.Fatalf("rejected reindex queued events: %+v", rows)
		}
		queued, err := repo.EnqueueCompanyMessages(f.owner, searchCompanyA)
		if err != nil || queued != 4 {
			t.Fatalf("owner reindex: %d, %v", queued, err)
		}
		rows := readOutbox(t)
		if len(rows) != 4 || rows[0].MessageID != f.a1 || rows[1].MessageID != f.a2 || rows[2].MessageID != f.a3 || rows[3].MessageID != f.b1 {
			t.Fatalf("company A events: %+v", rows)
		}
		for _, row := range rows {
			if row.CompanyID != searchCompanyA || row.Attempts != 0 || row.LastError != nil || row.DueIn > 0 {
				t.Fatalf("unexpected event: %+v", row)
			}
		}
		if _, err := db.ExecContext(ctx, `UPDATE search_index_outbox SET attempts = 3, last_error = 'boom', next_retry_at = now() + INTERVAL '1 hour'`); err != nil {
			t.Fatal(err)
		}
		queued, err = repo.EnqueueCompanyMessages(f.owner, searchCompanyA)
		if err != nil || queued != 4 {
			t.Fatalf("repeated reindex: %d, %v", queued, err)
		}
		again := readOutbox(t)
		if len(again) != 4 {
			t.Fatalf("repeated reindex duplicated events: %+v", again)
		}
		for i, row := range again {
			if row.MessageID != rows[i].MessageID || row.ID == rows[i].ID || row.Attempts != 0 || row.LastError != nil || row.DueIn > 0 {
				t.Fatalf("repeated reindex did not reset the event: %+v", row)
			}
		}
		if queued, err := repo.EnqueueCompanyMessages(f.otherOwner, searchCompanyB); err != nil || queued != 1 {
			t.Fatalf("company B reindex: %d, %v", queued, err)
		}
		var foreign int
		if err := db.GetContext(ctx, &foreign, `SELECT COUNT(*) FROM search_index_outbox WHERE company_id = $1 AND message_id = $2`, searchCompanyB, f.c1); err != nil || foreign != 1 {
			t.Fatalf("company B event: %d, %v", foreign, err)
		}
	})

	t.Run("constraints", func(t *testing.T) {
		_, err := db.ExecContext(ctx, `INSERT INTO search_index_outbox (company_id, message_id) VALUES ($1, $2)`, searchCompanyA, f.a1)
		if pgCode(err) != "23505" {
			t.Fatalf("duplicate message event: %v", err)
		}
		_, err = db.ExecContext(ctx, `UPDATE search_index_outbox SET attempts = -1 WHERE message_id = $1`, f.a1)
		if pgCode(err) != "23514" {
			t.Fatalf("negative attempts: %v", err)
		}
		if _, err := db.ExecContext(ctx, `DELETE FROM messages WHERE id = $1`, f.a3); err != nil {
			t.Fatal(err)
		}
		var left int
		if err := db.GetContext(ctx, &left, `SELECT COUNT(*) FROM search_index_outbox WHERE message_id = $1`, f.a3); err != nil || left != 0 {
			t.Fatalf("message deletion must cascade to its event: %d, %v", left, err)
		}
	})

	var claimed []domain.SearchOutboxEvent
	t.Run("claim leases a batch", func(t *testing.T) {
		first, err := repo.ClaimOutboxBatch(ctx, 2, time.Minute)
		if err != nil || len(first) != 2 || first[0].ID >= first[1].ID {
			t.Fatalf("first claim: %+v, %v", first, err)
		}
		for _, event := range first {
			if event.CompanyID != searchCompanyA || event.Attempts != 0 {
				t.Fatalf("claimed event: %+v", event)
			}
			if due := rowByID(t, event.ID).DueIn; due < 50 || due > 61 {
				t.Fatalf("lease of event %d ends in %.1fs, want about 60s", event.ID, due)
			}
		}
		rest, err := repo.ClaimOutboxBatch(ctx, 10, time.Minute)
		if err != nil || len(rest) != 2 {
			t.Fatalf("second claim: %+v, %v", rest, err)
		}
		for _, event := range rest {
			if event.ID == first[0].ID || event.ID == first[1].ID {
				t.Fatalf("leased event %d was claimed twice", event.ID)
			}
		}
		none, err := repo.ClaimOutboxBatch(ctx, 10, time.Minute)
		if err != nil || none == nil || len(none) != 0 {
			t.Fatalf("all events are leased, got %+v, %v", none, err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE search_index_outbox SET next_retry_at = now() - INTERVAL '1 second'`); err != nil {
			t.Fatal(err)
		}
		expired, err := repo.ClaimOutboxBatch(ctx, 10, time.Minute)
		if err != nil || len(expired) != 4 {
			t.Fatalf("expired leases must be claimable again: %+v, %v", expired, err)
		}
		// An expired worker may finish after another worker has claimed its batch.
		if err := repo.CompleteOutbox(ctx, []int64{first[0].ID}); err != nil {
			t.Fatal(err)
		}
		if err := repo.FailOutbox(ctx, []int64{first[1].ID}, "stale failure"); err != nil {
			t.Fatal(err)
		}
		for _, event := range expired {
			row := rowByID(t, event.ID)
			if row.Attempts != 0 || row.LastError != nil || row.DueIn < 50 {
				t.Fatalf("expired worker changed a renewed lease: %+v", row)
			}
		}
		claimed = expired
	})

	t.Run("fail backs off and records a bounded error", func(t *testing.T) {
		if len(claimed) < 3 {
			t.Skip("claim subtest failed")
		}
		target := claimed[0].ID
		reason := strings.Repeat("ж", 600) + "\x00\xff"
		if err := repo.FailOutbox(ctx, []int64{target, searchMissingID}, reason); err != nil {
			t.Fatal(err)
		}
		row := rowByID(t, target)
		if row.Attempts != 1 || row.LastError == nil || utf8.RuneCountInString(*row.LastError) != 500 ||
			*row.LastError != strings.Repeat("ж", 500) || row.DueIn < 3 || row.DueIn > 5.5 {
			t.Fatalf("first failure: attempts=%d due=%.1f error runes=%v", row.Attempts, row.DueIn, row.LastError != nil)
		}
		if err := repo.FailOutbox(ctx, []int64{target}, "second"); err != nil {
			t.Fatal(err)
		}
		if row := rowByID(t, target); row.Attempts != 2 || row.LastError == nil || *row.LastError != "second" || row.DueIn < 8 || row.DueIn > 10.5 {
			t.Fatalf("second failure: %+v", row)
		}
		if err := repo.FailOutbox(ctx, []int64{target}, ""); err != nil {
			t.Fatal(err)
		}
		if row := rowByID(t, target); row.Attempts != 3 || row.LastError != nil || row.DueIn < 18 || row.DueIn > 20.5 {
			t.Fatalf("third failure without reason: %+v", row)
		}
		for _, attempts := range []int{40, 2147483647} {
			if _, err := db.ExecContext(ctx, `UPDATE search_index_outbox SET attempts = $2 WHERE id = $1`, target, attempts); err != nil {
				t.Fatal(err)
			}
			if err := repo.FailOutbox(ctx, []int64{target}, "capped"); err != nil {
				t.Fatalf("failure with attempts=%d: %v", attempts, err)
			}
			wantAttempts := attempts + 1
			if attempts == 2147483647 {
				wantAttempts = attempts
			}
			if row := rowByID(t, target); row.Attempts != wantAttempts || row.DueIn < 3590 || row.DueIn > 3600.5 {
				t.Fatalf("backoff must be capped at one hour: %+v", row)
			}
		}
	})

	t.Run("complete deletes processed events", func(t *testing.T) {
		if len(claimed) < 3 {
			t.Skip("claim subtest failed")
		}
		done := []int64{claimed[1].ID, claimed[2].ID, searchMissingID}
		if err := repo.CompleteOutbox(ctx, done); err != nil {
			t.Fatal(err)
		}
		rows := readOutbox(t)
		if len(rows) != len(claimed)-2 {
			t.Fatalf("remaining events: %+v", rows)
		}
		for _, row := range rows {
			if row.ID == claimed[1].ID || row.ID == claimed[2].ID {
				t.Fatalf("completed event %d is still queued", row.ID)
			}
		}
	})
}

func TestSearchOutboxClaimsNewEventsBeforeRetriesPostgres(t *testing.T) {
	f := newSearchTestDB(t)
	if queued, err := f.repo.EnqueueCompanyMessages(f.owner, searchCompanyA); err != nil || queued != 4 {
		t.Fatalf("enqueue: %d, %v", queued, err)
	}
	// a1, a2 and a3 are overdue retries; b1 is new and became due after them.
	const prepare = `
		UPDATE search_index_outbox
		SET attempts = CASE WHEN message_id = $1 THEN 0 ELSE 2 END,
		    next_retry_at = now() - CASE message_id
		        WHEN $1 THEN INTERVAL '1 second'
		        WHEN $2 THEN INTERVAL '1 hour'
		        WHEN $3 THEN INTERVAL '3 hours'
		        ELSE INTERVAL '2 hours'
		    END
	`
	if _, err := f.db.ExecContext(f.ctx, prepare, f.b1, f.a1, f.a2); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		name     string
		message  int64
		attempts int
	}{
		{"new event", f.b1, 0},
		{"oldest retry", f.a2, 2},
		{"next retry", f.a3, 2},
		{"latest retry", f.a1, 2},
	} {
		events, err := f.repo.ClaimOutboxBatch(f.ctx, 1, time.Minute)
		if err != nil || len(events) != 1 || events[0].MessageID != step.message || events[0].Attempts != step.attempts {
			t.Fatalf("%s: claimed %+v, %v; want message %d with %d attempts", step.name, events, err, step.message, step.attempts)
		}
	}
	if events, err := f.repo.ClaimOutboxBatch(f.ctx, 1, time.Minute); err != nil || len(events) != 0 {
		t.Fatalf("leased new events must not be claimed again: %+v, %v", events, err)
	}
}
