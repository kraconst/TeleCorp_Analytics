package postgres_test

import (
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
	"github.com/kraconst/GO_server/internal/usecase"
)

func TestResponseCountWeightedMetricsPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	sync := postgres.NewTelegramSyncStorage(db)
	stats := postgres.NewAccountDailyStatsStorage(db)
	day := time.Date(2026, time.December, 2, 0, 0, 0, 0, time.UTC)
	// The first reply crosses midnight in Moscow. Two more replies on
	// day three take zero and 30 seconds, respectively.
	messages := []domain.Message{
		{TelegramMessageID: 1, Direction: domain.MessageDirectionIn, SentAt: day.Add(-181 * time.Minute)},
		{TelegramMessageID: 2, Direction: domain.MessageDirectionOut, SentAt: day.Add(-179 * time.Minute)},
	}
	for i := range 9 {
		messages = append(messages, domain.Message{
			TelegramMessageID: int64(3 + i), Direction: domain.MessageDirectionOut,
			SentAt: day.Add(24*time.Hour + time.Duration(i)*time.Minute),
		})
	}
	third := day.AddDate(0, 0, 2)
	messages = append(messages,
		domain.Message{TelegramMessageID: 12, Direction: domain.MessageDirectionIn, SentAt: third},
		domain.Message{TelegramMessageID: 13, Direction: domain.MessageDirectionOut, SentAt: third},
		domain.Message{TelegramMessageID: 14, Direction: domain.MessageDirectionIn, SentAt: third.Add(time.Minute)},
		domain.Message{TelegramMessageID: 15, Direction: domain.MessageDirectionOut, SentAt: third.Add(90 * time.Second)},
	)
	if _, err := sync.ImportDialog(ctx, 1, 10, usecase.TelegramDialog{TelegramUserID: 10001, Name: "Own client"}, messages); err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T) {
		t.Helper()
		rows, err := stats.GetByAccountAndDateRange(ctx, 1, 10, day, third)
		if err != nil || len(rows) != 3 || rows[0].ResponseCount != 1 || rows[1].ResponseCount != 0 ||
			rows[1].MessagesOut != 9 || rows[2].ResponseCount != 2 || rows[2].AvgResponseTime != 15*time.Second {
			t.Fatalf("unexpected response measurements: %+v, %v", rows, err)
		}
		for _, tc := range []struct {
			end  time.Time
			want time.Duration
		}{{day.AddDate(0, 0, 1), 120 * time.Second}, {third, 50 * time.Second}} {
			dash, err := stats.GetDashboard(ctx, 1, day, tc.end)
			if err != nil || dash.AvgResponseTime != tc.want {
				t.Fatalf("expected dashboard average %s, got %+v, %v", tc.want, dash, err)
			}
			ratings, err := stats.GetAccountRatings(ctx, 1, day, tc.end)
			if err != nil || len(ratings) == 0 || ratings[0].AccountID != 10 || ratings[0].AvgResponseTime != tc.want {
				t.Fatalf("expected rating average %s, got %+v, %v", tc.want, ratings, err)
			}
		}
	}
	t.Run("cached", check)

	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	applyMigrationFile(t, ctx, tx, "000024_response_count.down.sql")
	// The old schema has no measurement count, and account 20 has no transcript.
	execMigrationSQL(t, ctx, tx, `
		INSERT INTO account_daily_stats (account_id, day, messages_out, avg_response_time)
		VALUES (20, '2026-12-02', 9, 120000000000), (20, '2026-12-03', 9, 0)
	`)
	applyMigrationFile(t, ctx, tx, "000024_response_count.up.sql")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	t.Run("backfilled", check)
	var count int
	if err := db.GetContext(ctx, &count, `SELECT SUM(response_count) FROM account_daily_stats WHERE account_id = 20`); err != nil || count != 1 {
		t.Fatalf("legacy aggregate without messages: count=%d, %v", count, err)
	}

	// Confirming another chat switches the company to the live aggregation.
	if _, err := db.ExecContext(ctx, `
		INSERT INTO tags (id, company_id, name, slug) VALUES (401, 1, 'Личный чат', 'личный-чат');
		INSERT INTO chat_tags (chat_id, tag_id) VALUES (302, 401);
		INSERT INTO messages (chat_id, telegram_message_id, direction, sent_at) VALUES
			(302, 1, 'in', '2026-12-02T12:00:00Z'), (302, 2, 'out', '2026-12-02T14:00:00Z')
	`); err != nil {
		t.Fatal(err)
	}
	t.Run("excluding personal", check)
}

func TestResponseCountLegacyAveragePostgres(t *testing.T) {
	ctx, db := newTelegramSyncTestDB(t)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO account_daily_stats (account_id, day, messages_out, avg_response_time)
		VALUES (10, '2026-12-02', 1, 120000000000), (10, '2026-12-03', 9, 0)
	`); err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, time.December, 2, 0, 0, 0, 0, time.UTC)
	dash, err := postgres.NewAccountDailyStatsStorage(db).GetDashboard(ctx, 1, day, day.AddDate(0, 0, 1))
	if err != nil || dash.AvgResponseTime != 120*time.Second {
		t.Fatalf("legacy dashboard: %+v, %v", dash, err)
	}
}

func TestResponseCountReverseImportPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	sync := postgres.NewTelegramSyncStorage(db)
	dialog := usecase.TelegramDialog{TelegramUserID: 10001, Name: "Own client"}
	reply := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for _, msg := range []domain.Message{
		{TelegramMessageID: 2, Direction: domain.MessageDirectionOut, SentAt: reply},
		{TelegramMessageID: 1, Direction: domain.MessageDirectionIn, SentAt: reply.AddDate(0, 0, -30)},
	} {
		if _, err := sync.ImportDialog(ctx, 1, 10, dialog, []domain.Message{msg}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := postgres.NewAccountDailyStatsStorage(db).GetByAccountAndDateRange(ctx, 1, 10, reply, reply)
	if err != nil || len(rows) != 1 || rows[0].ResponseCount != 1 || rows[0].AvgResponseTime != 30*24*time.Hour ||
		rows[0].MessagesIn != 0 || rows[0].MessagesOut != 1 {
		t.Fatalf("reply after backfill: %+v, %v", rows, err)
	}
}

func TestResponseBackfillPreservesPartialHistoryPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO messages(chat_id, telegram_message_id, direction, sent_at)
		VALUES (301, 2, 'out', '2026-12-02T12:00Z');
		INSERT INTO account_daily_stats(account_id, day, messages_in, messages_out, active_chats, response_count, avg_response_time)
		VALUES (10, '2026-12-02', 4, 2, 3, 2, 60000000000)`); err != nil {
		t.Fatal(err)
	}
	dialog := usecase.TelegramDialog{TelegramUserID: 10001, Name: "Own client"}
	reply := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	messages := []domain.Message{{TelegramMessageID: 1, Direction: domain.MessageDirectionIn, SentAt: reply.AddDate(0, 0, -1)}}
	if _, err := postgres.NewTelegramSyncStorage(db).ImportDialog(ctx, 1, 10, dialog, messages); err != nil {
		t.Fatal(err)
	}
	rows, err := postgres.NewAccountDailyStatsStorage(db).GetByAccountAndDateRange(ctx, 1, 10, reply, reply)
	if err != nil || len(rows) != 1 || rows[0].ResponseCount != 2 || rows[0].AvgResponseTime != time.Minute || rows[0].ActiveChats != 3 {
		t.Fatalf("legacy aggregates after backfill: %+v, %v", rows, err)
	}
}

func TestResponseCountPerReplyWindowPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	stats := postgres.NewAccountDailyStatsStorage(db)
	day := func(offset int) time.Time {
		return time.Date(2026, time.December, 1+offset, 12, 0, 0, 0, time.UTC)
	}
	// One wide import. The second burst starts outside the window but has
	// another incoming message on the earliest eligible local calendar day.
	messages := []domain.Message{
		{TelegramMessageID: 1, Direction: domain.MessageDirectionIn, SentAt: day(-31)},
		{TelegramMessageID: 2, Direction: domain.MessageDirectionOut, SentAt: day(0)},
		{TelegramMessageID: 3, Direction: domain.MessageDirectionIn, SentAt: day(1)},
		{TelegramMessageID: 4, Direction: domain.MessageDirectionIn, SentAt: day(2)},
		{TelegramMessageID: 5, Direction: domain.MessageDirectionOut, SentAt: day(32).Add(2 * time.Hour)},
		{TelegramMessageID: 6, Direction: domain.MessageDirectionIn, SentAt: day(33)},
		{TelegramMessageID: 7, Direction: domain.MessageDirectionOut, SentAt: day(33)},
	}
	dialog := usecase.TelegramDialog{TelegramUserID: 10001, Name: "Own client"}
	if _, err := postgres.NewTelegramSyncStorage(db).ImportDialog(ctx, 1, 10, dialog, messages); err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T) {
		t.Helper()
		rows, err := stats.GetByAccountAndDateRange(ctx, 1, 10, day(-31), day(33))
		if err != nil || len(rows) != 6 {
			t.Fatalf("wide range: %+v, %v", rows, err)
		}
		for _, tc := range []struct {
			index, offset, count int
			avg                  time.Duration
		}{
			{1, 0, 0, 0},
			{4, 32, 1, (30*24 + 2) * time.Hour},
			{5, 33, 1, 0},
		} {
			date := day(tc.offset)
			single, err := stats.GetByAccountAndDateRange(ctx, 1, 10, date, date)
			if err != nil || len(single) != 1 {
				t.Fatalf("single day %v: %+v, %v", date, single, err)
			}
			for _, row := range []domain.AccountDailyStats{rows[tc.index], single[0]} {
				if row.ResponseCount != tc.count || row.AvgResponseTime != tc.avg {
					t.Fatalf("%v: got %+v, want count %d, mean %v", date, row, tc.count, tc.avg)
				}
			}
		}
	}
	t.Run("cached", check)
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	applyMigrationFile(t, ctx, tx, "000024_response_count.down.sql")
	// Simulate a cached mean produced by the old, unbounded calculation.
	execMigrationSQL(t, ctx, tx, `UPDATE account_daily_stats SET avg_response_time = 123 WHERE messages_out > 0`)
	applyMigrationFile(t, ctx, tx, "000024_response_count.up.sql")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	t.Run("backfilled", check)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO tags (id, company_id, name, slug) VALUES (401, 1, 'Личный чат', 'личный-чат');
		INSERT INTO chat_tags (chat_id, tag_id) VALUES (302, 401);
	`); err != nil {
		t.Fatal(err)
	}
	t.Run("excluding personal", check)
}
