package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
	"github.com/kraconst/GO_server/internal/usecase"
)

func TestTelegramSyncStorageImportAndRetry(t *testing.T) {
	ctx, db := newTelegramSyncTestDB(t)
	repo := postgres.NewTelegramSyncStorage(db)
	accounts, err := repo.ListSyncAccounts(ctx)
	if err != nil || len(accounts) != 3 || accounts[0] != (usecase.SyncAccountRef{CompanyID: 1, AccountID: 10}) ||
		accounts[1] != (usecase.SyncAccountRef{CompanyID: 1, AccountID: 14}) ||
		accounts[2] != (usecase.SyncAccountRef{CompanyID: 2, AccountID: 20}) {
		t.Fatalf("eligible accounts: %v, %v", accounts, err)
	}
	if _, err := repo.SyncAccountStatus(ctx, 1, 20); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign account status: %v", err)
	}
	if _, err := repo.DialogCheckpoint(ctx, 1, 20, 100); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign account checkpoint: %v", err)
	}
	if checkpoint, err := repo.DialogCheckpoint(ctx, 1, 10, 100); err != nil || checkpoint != 0 {
		t.Fatalf("empty dialog checkpoint: %d, %v", checkpoint, err)
	}

	dialog := usecase.TelegramDialog{TelegramUserID: 100, Name: "Contact", UnreadCount: 5}
	first := time.Date(2026, 11, 26, 20, 50, 0, 0, time.UTC)
	firstWaiting := first.Add(15 * time.Minute)
	latest := first.Add(16 * time.Minute)
	messages := []domain.Message{
		{TelegramMessageID: 4, Direction: domain.MessageDirectionIn, SentAt: latest},
		{TelegramMessageID: 1, Direction: domain.MessageDirectionIn, SentAt: first},
		{TelegramMessageID: 2, Direction: domain.MessageDirectionOut, SentAt: first.Add(10 * time.Minute)},
		{TelegramMessageID: 3, Direction: domain.MessageDirectionIn, SentAt: firstWaiting},
	}
	created, err := repo.ImportDialog(ctx, 1, 10, dialog, messages)
	if err != nil || created.ChatID == 0 || created.NewMessages != 4 {
		t.Fatalf("first import: %+v, %v", created, err)
	}
	if checkpoint, err := repo.DialogCheckpoint(ctx, 1, 10, 100); err != nil || checkpoint != 4 {
		t.Fatalf("dialog checkpoint: %d, %v", checkpoint, err)
	}
	assertTelegramChat := func(wantUnread int, wantLatest time.Time, wantWaiting *time.Time, wantStatus domain.ChatStatus, wantSource domain.StatusSource) {
		t.Helper()
		var chat domain.Chat
		if err := db.GetContext(ctx, &chat, `SELECT unread_count, last_message_at, awaiting_reply_since, status, status_source FROM chats WHERE id = $1`, created.ChatID); err != nil {
			t.Fatal(err)
		}
		if chat.UnreadCount != wantUnread || !chat.LastMessageAt.Equal(wantLatest) || chat.Status != wantStatus || chat.StatusSource != wantSource ||
			(wantWaiting == nil && chat.AwaitingReplySince != nil) ||
			(wantWaiting != nil && (chat.AwaitingReplySince == nil || !chat.AwaitingReplySince.Equal(*wantWaiting))) {
			t.Fatalf("unexpected chat state: %+v", chat)
		}
	}
	assertTelegramChat(5, latest, &firstWaiting, domain.ChatStatusNewLead, domain.StatusSourceAuto)
	if _, err := db.ExecContext(ctx, `UPDATE chats SET status = 'lost', status_source = 'manual' WHERE id = $1`, created.ChatID); err != nil {
		t.Fatal(err)
	}
	dialog.Name = "Renamed"
	dialog.UnreadCount = 1
	retry, err := repo.ImportDialog(ctx, 1, 10, dialog, messages)
	if err != nil || retry.ChatID != created.ChatID || retry.NewMessages != 0 {
		t.Fatalf("retry import: %+v, %v", retry, err)
	}
	assertTelegramChat(1, latest, &firstWaiting, domain.ChatStatusLost, domain.StatusSourceManual)
	var name string
	if err := db.GetContext(ctx, &name, `SELECT name FROM contacts WHERE company_id = 1 AND telegram_user_id = 100`); err != nil || name != dialog.Name {
		t.Fatalf("updated contact name: %q, %v", name, err)
	}
	var stats []domain.AccountDailyStats
	if err := db.SelectContext(ctx, &stats, `SELECT day, messages_in, messages_out, active_chats, new_contacts, avg_response_time FROM account_daily_stats WHERE account_id = 10 ORDER BY day`); err != nil {
		t.Fatal(err)
	}
	if len(stats) != 2 || stats[0].Day.Format(time.DateOnly) != "2026-11-26" || stats[0].MessagesIn != 1 || stats[0].MessagesOut != 0 || stats[0].ActiveChats != 1 || stats[0].NewContacts != 1 || stats[0].AvgResponseTime != 0 ||
		stats[1].Day.Format(time.DateOnly) != "2026-11-27" || stats[1].MessagesIn != 2 || stats[1].MessagesOut != 1 || stats[1].ActiveChats != 1 || stats[1].NewContacts != 0 || stats[1].AvgResponseTime <= 0 {
		t.Fatalf("company-local daily counters after retry: %+v", stats)
	}
	answeredAt := latest.Add(time.Minute)
	if _, err := repo.ImportDialog(ctx, 1, 10, dialog, []domain.Message{{TelegramMessageID: 5, Direction: domain.MessageDirectionOut, SentAt: answeredAt}}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ImportDialog(ctx, 1, 10, dialog, []domain.Message{{TelegramMessageID: 6, Direction: domain.MessageDirectionIn, SentAt: first.Add(-time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	assertTelegramChat(1, answeredAt, nil, domain.ChatStatusLost, domain.StatusSourceManual)
	var activity time.Time
	if err := db.GetContext(ctx, &activity, `SELECT last_activity_at FROM accounts WHERE id = 10`); err != nil || !activity.Equal(answeredAt) {
		t.Fatalf("account activity after older import: %v, %v", activity, err)
	}
	otherChat, err := repo.ImportDialog(ctx, 1, 14, dialog, nil)
	if err != nil || otherChat.ChatID == 0 || otherChat.ChatID == created.ChatID || otherChat.NewMessages != 0 {
		t.Fatalf("existing contact on second account: %+v, %v", otherChat, err)
	}
	var newContacts int
	if err := db.GetContext(ctx, &newContacts, `SELECT COALESCE(SUM(new_contacts), 0) FROM account_daily_stats`); err != nil || newContacts != 1 {
		t.Fatalf("same-company contact counted %d times: %v", newContacts, err)
	}
}

func TestTelegramSyncStorageExpiresOnlyStalePersonalSuggestion(t *testing.T) {
	ctx, db := newTelegramSyncTestDB(t)
	repo := postgres.NewTelegramSyncStorage(db)
	dialog := usecase.TelegramDialog{TelegramUserID: 100, Name: "Contact"}
	at := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	msg := func(id int64, offset time.Duration) domain.Message {
		return domain.Message{TelegramMessageID: id, Direction: domain.MessageDirectionIn, SentAt: at.Add(offset)}
	}
	importBatch := func(items ...domain.Message) int64 {
		t.Helper()
		result, err := repo.ImportDialog(ctx, 1, 10, dialog, items)
		if err != nil {
			t.Fatal(err)
		}
		return result.ChatID
	}
	chatID := importBatch(msg(101, 0))
	other, err := repo.ImportDialog(ctx, 2, 20, dialog, []domain.Message{msg(101, 0)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO tags (id, company_id, name, slug) VALUES
		(1, 1, 'Личный чат', 'личный-чат'), (2, 1, 'Заказ', 'заказ'), (3, 2, 'Личный чат', 'личный-чат')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO chat_tags (chat_id, tag_id, source, state) VALUES
		($1, 1, 'auto', 'suggested'), ($1, 2, 'auto', 'active'), ($2, 3, 'auto', 'suggested')`, chatID, other.ChatID); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		var got string
		if err := db.GetContext(ctx, &got, `
			SELECT string_agg(tag_id || ':' || source || ':' || state, ',' ORDER BY tag_id) FROM chat_tags`); err != nil {
			t.Fatal(err)
		}
		if got != want+"2:auto:active,3:auto:suggested" {
			t.Fatalf("unexpected assignments: %s", got)
		}
	}
	importBatch(msg(101, 0))
	check("1:auto:suggested,")
	importBatch(msg(101, 0), msg(100, 0), msg(200, -time.Hour))
	check("1:auto:suggested,")
	importBatch(msg(102, 0), msg(99, -time.Hour))
	check("")
	candidates, err := postgres.NewChatStorage(db).ListAutoTagCandidates(ctx, 1, chatID)
	if err != nil || len(candidates) != 1 || candidates[0].Slug != domain.PersonalChatTagSlug {
		t.Fatalf("personal suggestion should be eligible again: %+v, %v", candidates, err)
	}
	for i, pair := range [][2]string{{"auto", "muted"}, {"manual", "active"}, {"auto", "suggested"}} {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO chat_tags (chat_id, tag_id, source, state) VALUES ($1, 1, $2, $3)
			ON CONFLICT (chat_id, tag_id) DO UPDATE SET source = EXCLUDED.source, state = EXCLUDED.state`,
			chatID, pair[0], pair[1]); err != nil {
			t.Fatal(err)
		}
		importBatch(msg(90+int64(i), time.Duration(i+1)*time.Minute))
		if pair[1] == "suggested" {
			check("")
		} else {
			check("1:" + pair[0] + ":" + pair[1] + ",")
		}
	}
}

func TestTelegramSyncStorageBurstAvgResponseTime(t *testing.T) {
	ctx, db := newTelegramSyncTestDB(t)
	repo := postgres.NewTelegramSyncStorage(db)
	base := time.Date(2026, 11, 28, 7, 0, 0, 0, time.UTC) // 10:00 Europe/Moscow
	dialog := usecase.TelegramDialog{TelegramUserID: 200, Name: "Burst Client", Username: "burst", UnreadCount: 0}
	messages := []domain.Message{
		{TelegramMessageID: 1, Direction: domain.MessageDirectionIn, Text: "m1", SentAt: base},
		{TelegramMessageID: 2, Direction: domain.MessageDirectionIn, Text: "m2", SentAt: base.Add(5 * time.Minute)},
		{TelegramMessageID: 3, Direction: domain.MessageDirectionIn, Text: "m3", SentAt: base.Add(15 * time.Minute)},
		{TelegramMessageID: 4, Direction: domain.MessageDirectionOut, Text: "reply", SentAt: base.Add(20 * time.Minute)},
	}
	if _, err := repo.ImportDialog(ctx, 1, 10, dialog, messages); err != nil {
		t.Fatalf("ImportDialog burst: %v", err)
	}
	var got domain.AccountDailyStats
	if err := db.GetContext(ctx, &got, `SELECT active_chats, avg_response_time, response_count FROM account_daily_stats WHERE account_id = 10 AND day = '2026-11-28'`); err != nil {
		t.Fatalf("select stats: %v", err)
	}
	if got.ActiveChats != 1 || got.ResponseCount != 1 || got.AvgResponseTime != 20*time.Minute {
		t.Fatalf("expected one 20m response from the first incoming message in the burst, got %+v", got)
	}
}

func TestTelegramSyncStorageRollsBackDialogOnMessageError(t *testing.T) {
	ctx, db := newTelegramSyncTestDB(t)
	repo := postgres.NewTelegramSyncStorage(db)
	dialog := usecase.TelegramDialog{TelegramUserID: 100, Name: "Contact"}
	if _, err := repo.ImportDialog(ctx, 2, 10, dialog, nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign account import: %v", err)
	}
	if _, err := repo.ImportDialog(ctx, 1, 13, dialog, nil); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("inactive account import: %v", err)
	}
	sent := time.Now().UTC()
	messages := []domain.Message{
		{TelegramMessageID: 1, Direction: domain.MessageDirectionIn, SentAt: sent},
		{TelegramMessageID: 2, Direction: "invalid", SentAt: sent},
	}
	if result, err := repo.ImportDialog(ctx, 1, 10, dialog, messages); err == nil || result != (usecase.SyncDialogResult{}) {
		t.Fatalf("failed dialog reported progress: %+v, %v", result, err)
	}
	const countPartial = `
		SELECT (SELECT COUNT(*) FROM contacts) + (SELECT COUNT(*) FROM chats) +
			(SELECT COUNT(*) FROM messages) + (SELECT COUNT(*) FROM account_daily_stats) +
			(SELECT COUNT(*) FROM accounts WHERE last_activity_at IS NOT NULL)
	`
	var partial int
	if err := db.GetContext(ctx, &partial, countPartial); err != nil || partial != 0 {
		t.Fatalf("partial import survived rollback: %d rows, %v", partial, err)
	}
}

func TestTelegramSyncStorageSearchOutbox(t *testing.T) {
	ctx, db := newTelegramSyncTestDB(t)
	type outboxRow struct {
		CompanyID int64   `db:"company_id"`
		MessageID int64   `db:"message_id"`
		Attempts  int     `db:"attempts"`
		LastError *string `db:"last_error"`
	}
	readOutbox := func(t *testing.T) []outboxRow {
		t.Helper()
		rows := make([]outboxRow, 0)
		if err := db.SelectContext(ctx, &rows, `SELECT company_id, message_id, attempts, last_error FROM search_index_outbox ORDER BY message_id`); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	messageID := func(t *testing.T, accountID, telegramMessageID int64) int64 {
		t.Helper()
		var id int64
		const query = `SELECT m.id FROM messages m JOIN chats c ON c.id = m.chat_id WHERE c.account_id = $1 AND m.telegram_message_id = $2`
		if err := db.GetContext(ctx, &id, query, accountID, telegramMessageID); err != nil {
			t.Fatal(err)
		}
		return id
	}
	dialog := usecase.TelegramDialog{TelegramUserID: 100, Name: "Contact"}
	sent := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	message := func(telegramID int64) domain.Message {
		return domain.Message{TelegramMessageID: telegramID, Direction: domain.MessageDirectionIn, Text: "text", SentAt: sent.Add(time.Duration(telegramID) * time.Minute)}
	}

	disabled := postgres.NewTelegramSyncStorage(db)
	if result, err := disabled.ImportDialog(ctx, 1, 10, dialog, []domain.Message{message(1), message(2)}); err != nil || result.NewMessages != 2 {
		t.Fatalf("import without search outbox: %+v, %v", result, err)
	}
	if rows := readOutbox(t); len(rows) != 0 {
		t.Fatalf("disabled search outbox queued events: %+v", rows)
	}

	enabled := postgres.NewTelegramSyncStorage(db)
	enabled.EnableSearchOutbox()
	batch := []domain.Message{message(1), message(2), message(3), message(4)}
	if result, err := enabled.ImportDialog(ctx, 1, 10, dialog, batch); err != nil || result.NewMessages != 2 {
		t.Fatalf("import with search outbox: %+v, %v", result, err)
	}
	third, fourth := messageID(t, 10, 3), messageID(t, 10, 4)
	rows := readOutbox(t)
	if len(rows) != 2 || rows[0].MessageID != third || rows[1].MessageID != fourth {
		t.Fatalf("only newly inserted messages must be queued, got %+v (want %d, %d)", rows, third, fourth)
	}
	for _, row := range rows {
		if row.CompanyID != 1 || row.Attempts != 0 || row.LastError != nil {
			t.Fatalf("unexpected outbox event: %+v", row)
		}
	}
	if result, err := enabled.ImportDialog(ctx, 1, 10, dialog, batch); err != nil || result.NewMessages != 0 {
		t.Fatalf("repeated import with search outbox: %+v, %v", result, err)
	}
	if rows := readOutbox(t); len(rows) != 2 {
		t.Fatalf("repeated import duplicated outbox events: %+v", rows)
	}
	if result, err := enabled.ImportDialog(ctx, 2, 20, dialog, []domain.Message{message(1)}); err != nil || result.NewMessages != 1 {
		t.Fatalf("second company import: %+v, %v", result, err)
	}
	foreign := messageID(t, 20, 1)
	var foreignCompany int64
	if err := db.GetContext(ctx, &foreignCompany, `SELECT company_id FROM search_index_outbox WHERE message_id = $1`, foreign); err != nil || foreignCompany != 2 {
		t.Fatalf("outbox event must carry the importing company: %d, %v", foreignCompany, err)
	}
}

func TestTelegramSyncStorageSearchOutboxRollsBackWithImport(t *testing.T) {
	ctx, db := newTelegramSyncTestDB(t)
	repo := postgres.NewTelegramSyncStorage(db)
	repo.EnableSearchOutbox()
	dialog := usecase.TelegramDialog{TelegramUserID: 100, Name: "Contact"}
	sent := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	countImported := func(t *testing.T) int {
		t.Helper()
		var count int
		const query = `SELECT (SELECT COUNT(*) FROM messages) + (SELECT COUNT(*) FROM search_index_outbox) + (SELECT COUNT(*) FROM chats)`
		if err := db.GetContext(ctx, &count, query); err != nil {
			t.Fatal(err)
		}
		return count
	}

	invalid := []domain.Message{
		{TelegramMessageID: 1, Direction: domain.MessageDirectionIn, SentAt: sent},
		{TelegramMessageID: 2, Direction: "invalid", SentAt: sent},
	}
	if result, err := repo.ImportDialog(ctx, 1, 10, dialog, invalid); err == nil || result != (usecase.SyncDialogResult{}) {
		t.Fatalf("failed dialog reported progress: %+v, %v", result, err)
	}
	if count := countImported(t); count != 0 {
		t.Fatalf("message failure left %d imported rows or outbox events", count)
	}

	if _, err := db.ExecContext(ctx, `ALTER TABLE search_index_outbox ADD CONSTRAINT test_reject_outbox CHECK (company_id <> 1)`); err != nil {
		t.Fatal(err)
	}
	valid := []domain.Message{{TelegramMessageID: 1, Direction: domain.MessageDirectionIn, SentAt: sent}}
	if result, err := repo.ImportDialog(ctx, 1, 10, dialog, valid); err == nil || result != (usecase.SyncDialogResult{}) {
		t.Fatalf("outbox failure must fail the import: %+v, %v", result, err)
	}
	if count := countImported(t); count != 0 {
		t.Fatalf("outbox failure left %d imported rows", count)
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE search_index_outbox DROP CONSTRAINT test_reject_outbox`); err != nil {
		t.Fatal(err)
	}
	if result, err := repo.ImportDialog(ctx, 1, 10, dialog, valid); err != nil || result.NewMessages != 1 {
		t.Fatalf("import after outbox recovery: %+v, %v", result, err)
	}
	if count := countImported(t); count != 3 {
		t.Fatalf("expected one chat, one message and one outbox event, got %d rows", count)
	}
}

func newTelegramSyncTestDB(t *testing.T) (context.Context, *sqlx.DB) {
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
	schema := fmt.Sprintf("telegram_sync_test_%d", time.Now().UnixNano())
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
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("could not parse test PostgreSQL connection settings")
	}
	config.RuntimeParams["search_path"] = schema
	db := sqlx.NewDb(stdlib.OpenDB(*config), "pgx")
	t.Cleanup(func() { db.Close() })
	for _, migration := range []string{
		"000001_init_schema.up.sql",
		"000002_create_messages.up.sql",
		"000003_create_contacts_and_chats.up.sql",
		"000004_create_account_daily_stats.up.sql",
		"000005_create_alerts.up.sql",
		"000009_unique_active_alerts.up.sql",
		"000015_client_reply_wait_boundary.up.sql",
		"000016_chat_tags.up.sql",
		"000018_account_first_imports.up.sql",
		"000019_message_search_outbox.up.sql",
		"000021_custom_alert_rules.up.sql",
		"000022_suggested_chat_tags.up.sql",
		"000023_confirmed_personal_chats.up.sql",
		"000024_response_count.up.sql",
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
		INSERT INTO companies (id, name, timezone) VALUES (1, 'First', 'Europe/Moscow'), (2, 'Second', 'UTC');
		INSERT INTO employees (id, company_id, name) VALUES (1, 1, 'First employee'), (2, 2, 'Second employee');
		INSERT INTO accounts (id, company_id, employee_id, phone, status, session) VALUES
			(10, 1, 1, '+10000000010', 'active', decode('01', 'hex')),
			(11, 1, 1, '+10000000011', 'active', NULL),
			(12, 1, 1, '+10000000012', 'active', decode('', 'hex')),
			(13, 1, 1, '+10000000013', 'disconnected', decode('01', 'hex')),
			(14, 1, 1, '+10000000014', 'active', decode('01', 'hex')),
			(20, 2, 2, '+10000000020', 'active', decode('01', 'hex'));
	`
	if _, err := db.ExecContext(ctx, fixtures); err != nil {
		t.Fatalf("seed test schema: %v", err)
	}
	return ctx, db
}
