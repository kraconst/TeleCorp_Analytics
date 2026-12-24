package postgres_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/storage/postgres"
)

func TestPersonalChatWorkingMetricsPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	applySuggestedTagMigration(t, ctx, db, "up")
	migration, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", "000019_confirmed_personal_chats.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, string(migration)); err != nil {
		t.Fatalf("apply confirmed personal chat migration: %v", err)
	}

	const fixture = `
		INSERT INTO tags (id, company_id, name, slug) VALUES (401, 1, 'Личный чат', 'личный-чат');
		INSERT INTO chat_tags (chat_id, tag_id, source, state) VALUES (302, 401, 'auto', 'suggested');
		INSERT INTO contacts (id, company_id, telegram_user_id, name) VALUES
			(104, 1, 10004, 'Working contact'), (105, 1, 10005, 'Empty working dialog');
		INSERT INTO chats (id, account_id, contact_id, last_message_at) VALUES
			(304, 15, 104, '2026-12-01T22:00:00Z'), (305, 10, 105, '2026-12-01T22:00:00Z');
		UPDATE chats SET awaiting_reply_since = '2026-12-01T00:00:00Z' WHERE id IN (301, 302);
		INSERT INTO messages (chat_id, telegram_message_id, direction, sent_at) VALUES
			(301, 501, 'in', '2026-12-01T20:59:00Z'),
			(301, 502, 'in', '2026-12-01T21:01:00Z'),
			(301, 503, 'out', '2026-12-01T21:04:00Z'),
			(302, 601, 'in', '2026-12-01T21:30:00Z'),
			(302, 602, 'out', '2026-12-01T21:31:00Z'),
			(302, 603, 'in', '2026-12-01T21:50:00Z'),
			(302, 604, 'out', '2026-12-01T21:52:00Z'),
			(302, 605, 'in', '2026-12-01T21:59:00Z'),
			(304, 701, 'in', '2026-12-01T22:00:00Z');
		INSERT INTO account_daily_stats (account_id, day, messages_in, messages_out, active_chats, new_contacts, avg_response_time) VALUES
			(10, '2026-12-02', 1, 1, 1, 1, 300000000000),
			(15, '2026-12-02', 4, 2, 2, 2, 90000000000),
			(20, '2026-12-02', 11, 12, 3, 4, 0);
	`
	if _, err := db.ExecContext(ctx, fixture); err != nil {
		t.Fatalf("seed working metrics: %v", err)
	}

	stats := postgres.NewAccountDailyStatsStorage(db)
	day := time.Date(2026, time.December, 2, 0, 0, 0, 0, time.UTC)
	checkLegacy := func() {
		t.Helper()
		dashboard, err := stats.GetDashboard(ctx, 1, day, day)
		if err != nil || dashboard.MessagesIn != 5 || dashboard.MessagesOut != 3 ||
			dashboard.ActiveChats != 3 || dashboard.NewContacts != 3 || dashboard.UnansweredChats != 2 {
			t.Fatalf("cached working dashboard: %+v, %v", dashboard, err)
		}
	}
	checkLegacy()

	if _, err := db.ExecContext(ctx, `UPDATE chat_tags SET state = 'active', source = 'manual' WHERE chat_id = 302 AND tag_id = 401`); err != nil {
		t.Fatal(err)
	}
	dashboard, err := stats.GetDashboard(ctx, 1, day, day)
	if err != nil || dashboard.MessagesIn != 2 || dashboard.MessagesOut != 1 ||
		dashboard.ActiveChats != 2 || dashboard.NewContacts != 2 || dashboard.UnansweredChats != 1 ||
		dashboard.AvgResponseTime != 5*time.Minute {
		t.Fatalf("dashboard excluding confirmed personal history: %+v, %v", dashboard, err)
	}
	rows, err := stats.GetByCompanyAndDateRange(ctx, 1, day, day)
	if err != nil || len(rows) != 2 || rows[0].AccountID != 10 || rows[1].AccountID != 15 ||
		rows[0].MessagesIn != 1 || rows[0].MessagesOut != 1 || rows[0].NewContacts != 1 ||
		rows[1].MessagesIn != 1 || rows[1].MessagesOut != 0 || rows[1].NewContacts != 1 {
		t.Fatalf("daily working stats: %+v, %v", rows, err)
	}
	account, err := stats.GetByAccountAndDateRange(ctx, 1, 15, day, day)
	if err != nil || len(account) != 1 || account[0] != rows[1] {
		t.Fatalf("account daily working stats: %+v, %v", account, err)
	}
	if account, err := stats.GetByAccountAndDateRange(ctx, 1, 20, day, day); err != nil || len(account) != 0 {
		t.Fatalf("foreign account stats exposed: %+v, %v", account, err)
	}
	ratings, err := stats.GetAccountRatings(ctx, 1, day, day)
	if err != nil || len(ratings) == 0 || ratings[0].AccountID != 10 || ratings[0].TotalMessages != 2 {
		t.Fatalf("working account ranking: %+v, %v", ratings, err)
	}
	var secondAccountFound bool
	for _, rating := range ratings {
		if rating.AccountID == 15 {
			secondAccountFound = true
			if rating.TotalMessages != 1 || rating.ActiveChats != 1 || rating.NewContacts != 1 {
				t.Fatalf("personal chat remained in working account rating: %+v", rating)
			}
		}
	}
	if !secondAccountFound {
		t.Fatal("working account missing from ratings")
	}
	other, err := stats.GetDashboard(ctx, 2, day, day)
	if err != nil || other.MessagesIn != 11 || other.MessagesOut != 12 || other.NewContacts != 4 {
		t.Fatalf("unrelated tenant cached dashboard changed: %+v, %v", other, err)
	}

	if _, err := db.ExecContext(ctx, `UPDATE chat_tags SET state = 'muted' WHERE chat_id = 302 AND tag_id = 401`); err != nil {
		t.Fatal(err)
	}
	checkLegacy()
}
