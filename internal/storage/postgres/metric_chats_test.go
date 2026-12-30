package postgres_test

import (
	"slices"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
)

func TestMetricChatsPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	// At local midnight the assignee changes and the new manager replies.
	// The two days have equal active counts but different sets of chats.
	const fixture = `
 INSERT INTO account_daily_stats (account_id,day,active_chats) VALUES
    (10,'2020-11-29',2),(10,'2020-11-30',2),(20,'2020-11-30',50);
 INSERT INTO account_assignments (account_id,employee_id,from_time,to_time) VALUES
    (10,1,'2020-11-28T00:00Z','2020-11-29T21:00Z'),
    (10,3,'2020-11-29T21:00Z',NULL);
 INSERT INTO chats (id,account_id,contact_id) VALUES (304,11,101);
 INSERT INTO messages (chat_id,telegram_message_id,direction,sent_at) VALUES
    (301,1,'in','2020-11-29T20:59Z'),
    (301,2,'out','2020-11-29T21:00Z'),
    (301,3,'out','2020-11-29T21:01Z'),
    (302,1,'in','2020-11-29T19:00Z'),
    (303,1,'in','2020-11-29T19:00Z'),
    (304,1,'out','2020-11-30T12:00Z');
 INSERT INTO tags (id,company_id,name,slug) VALUES
    (401,1,'A','a'),(402,1,'B','b'),(403,1,'Личный чат','личный-чат');
 INSERT INTO chat_tags (chat_id,tag_id,source,state) VALUES
    (301,401,'manual','active'),(301,402,'auto','active'),(302,401,'auto','muted');
 INSERT INTO alerts (company_id,chat_id,type,created_at) VALUES
    (1,301,'complaint','2020-11-29T21:00Z'),
    (1,302,'urgent','2020-11-29T12:00Z'),
    (1,304,'personal_chat','2020-11-29T12:00Z'),
    (2,303,'urgent','2020-11-29T12:00Z');
 UPDATE chats SET awaiting_reply_since=NOW()-INTERVAL '1 day' WHERE id IN (301,303);`
	if _, err := db.ExecContext(ctx, fixture); err != nil {
		t.Fatal(err)
	}
	stats := postgres.NewAccountDailyStatsStorage(db)
	from := time.Date(2020, 11, 29, 0, 0, 0, 0, time.UTC)
	q := domain.MetricChatQuery{From: from, To: from.AddDate(0, 0, 1), Limit: 51}
	check := func(group, key string, metric domain.MetricKey, want ...int64) {
		t.Helper()
		q.GroupBy, q.GroupKey = group, key
		q.Metrics = []domain.MetricKey{metric}
		if metric == "formula" {
			q.Metrics = []domain.MetricKey{domain.MetricMessagesIn, domain.MetricMessagesOut}
		}
		got, err := stats.GetMetricChats(ctx, 1, q)
		if err != nil || got == nil {
			t.Fatalf("%+v: %v (%v)", q, got, err)
		}
		ids := make([]int64, len(got))
		for i, chat := range got {
			ids[i] = chat.ChatID
			if chat.ChatID == 301 && (chat.ContactName != "Own client" || chat.AccountLabel != "+10000000010") {
				t.Fatalf("unexpected labels: %+v", chat)
			}
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("%+v: got %v, want %v", q, ids, want)
		}
	}
	check("none", "", domain.MetricAvgResponseTime, 301)
	check("none", "", domain.MetricMaxResponseTime, 301)
	check("employee", "1", domain.MetricMaxResponseTime)
	check("employee", "3", domain.MetricMaxResponseTime, 301)
	check("none", "", domain.MetricOverdueShare, 301, 302, 304)
	check("employee", "3", domain.MetricTotalChats, 301)
	check("none", "", domain.MetricMessagesOut, 301, 304)
	check("none", "", domain.MetricNewContacts, 301, 302)
	check("none", "", domain.MetricActiveChats, 301, 302)
	check("none", "", domain.MetricUnansweredChats, 301)
	check("employee", "", domain.MetricTotalMessages, 301)
	check("employee", "1", domain.MetricMessagesIn, 301)
	check("employee", "1", domain.MetricAvgResponseTime)
	check("employee", "3", domain.MetricAvgResponseTime, 301)
	check("employee", "3", domain.MetricUnansweredChats, 301)
	check("day", "2020-11-29", domain.MetricMessagesIn, 301, 302)
	check("week", "2020-11-30", domain.MetricActiveChats, 301, 304)
	check("status", "negotiation", domain.MetricTotalMessages, 301)
	check("account", "15", domain.MetricTotalMessages, 302)
	check("tag", "", "formula", 301, 302, 304)
	check("tag", "402", "formula", 301)
	check("tag", "untagged", domain.MetricMessagesIn, 302)
	check("alert_type", "complaint", domain.MetricAlertsCount, 301)
	check("none", "", domain.MetricAlertsCount, 301, 302)

	q.AfterID, q.Limit = 301, 1
	check("none", "", domain.MetricActiveChats, 302)
	check("none", "", "formula", 302)
	q.AfterID, q.Limit = 0, 51
	q.Filters = domain.MetricFilters{EmployeeIDs: []int64{1}, AccountIDs: []int64{10}}
	check("employee", "3", domain.MetricAvgResponseTime)
	check("account", "10", domain.MetricMessagesIn, 301)
	check("alert_type", "complaint", domain.MetricAlertsCount)
	q.Filters = domain.MetricFilters{}
	// The imported peak remains 10 vs 2 even if only 1 vs 2 (then 0 vs 2)
	// messages survive. Never substitute chats from the second day.
	if _, err := db.ExecContext(ctx, `
		UPDATE account_daily_stats SET active_chats=10 WHERE account_id=10 AND day='2020-11-29';
		DELETE FROM messages WHERE chat_id=302`); err != nil {
		t.Fatal(err)
	}
	check("none", "", domain.MetricActiveChats, 301)
	check("none", "", domain.MetricTotalChats, 301, 302, 304)
	check("tag", "", domain.MetricActiveChats, 301, 304)
	if _, err := db.ExecContext(ctx, `DELETE FROM messages WHERE chat_id=301 AND telegram_message_id=1`); err != nil {
		t.Fatal(err)
	}
	check("none", "", domain.MetricActiveChats)
	if _, err := db.ExecContext(ctx, `INSERT INTO chat_tags (chat_id,tag_id) VALUES (301,403)`); err != nil {
		t.Fatal(err)
	}
	check("none", "", domain.MetricActiveChats, 304)
	check("none", "", domain.MetricAlertsCount, 302)
	check("none", "", domain.MetricUnansweredChats)
	check("none", "", domain.MetricOverdueShare, 302, 304)
	check("none", "", domain.MetricTotalChats, 302, 304)
	check("employee", "3", domain.MetricAvgResponseTime)
	check("tag", "401", domain.MetricTotalMessages)
}

func TestMaxResponseChatTiesPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO chats (id,account_id,contact_id) VALUES (304,11,101);
		INSERT INTO messages (chat_id,telegram_message_id,direction,sent_at)
		SELECT id,1,'in','2020-11-29T12:00Z' FROM chats WHERE id BETWEEN 301 AND 304
		UNION ALL
		SELECT id,2,'out','2020-11-29T12:00Z'::timestamptz +
		       CASE id WHEN 303 THEN INTERVAL '3 hours' WHEN 304 THEN INTERVAL '1 minute' ELSE INTERVAL '2 minutes' END
		FROM chats WHERE id BETWEEN 301 AND 304`); err != nil {
		t.Fatal(err)
	}
	stats := postgres.NewAccountDailyStatsStorage(db)
	day := time.Date(2020, 11, 29, 0, 0, 0, 0, time.UTC)
	q := domain.MetricChatQuery{From: day, To: day, GroupBy: "none", Metrics: []domain.MetricKey{domain.MetricMaxResponseTime}, Limit: 1}
	for _, id := range []int64{301, 302, 0} {
		got, err := stats.GetMetricChats(ctx, 1, q)
		if err != nil || id == 0 && len(got) != 0 || id != 0 && (len(got) != 1 || got[0].ChatID != id) {
			t.Fatalf("global maximum before pagination, expected %d, got %+v (%v)", id, got, err)
		}
		q.AfterID = id
	}
}
