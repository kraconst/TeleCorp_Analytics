package postgres_test

import (
	"slices"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
)

func TestMetricFiltersPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	// 304 is an earlier conversation with the same client on an unassigned
	// account. Filtering it out must not turn 301 into a new contact.
	const fixture = `
 INSERT INTO account_assignments (account_id,employee_id,from_time,to_time) VALUES
    (10,1,'2020-11-28T00:00Z','2020-11-29T21:00Z'),
    (10,3,'2020-11-29T21:00Z',NULL),(15,1,'2020-11-28T00:00Z',NULL),
    (20,2,'2020-11-28T00:00Z',NULL);
 INSERT INTO chats (id,account_id,contact_id) VALUES (304,11,101);
 INSERT INTO messages (chat_id,telegram_message_id,direction,sent_at) VALUES
    (304,1,'in','2020-11-29T18:00Z'),(301,1,'in','2020-11-29T20:59Z'),
    (301,2,'out','2020-11-29T21:00Z'),(302,1,'in','2020-11-29T21:30Z'),
    (303,1,'in','2020-11-29T21:30Z');
 INSERT INTO tags (id,company_id,name,slug) VALUES
    (401,1,'A','a'),(402,1,'B','b'),(403,1,'Личный чат','личный-чат'),(404,2,'A','a');
 INSERT INTO chat_tags (chat_id,tag_id,source,state) VALUES
    (301,401,'manual','active'),(301,402,'auto','active'),(302,401,'auto','muted'),
    (302,402,'auto','suggested'),(303,404,'manual','active');
 INSERT INTO alerts (company_id,chat_id,type,created_at,resolved_at) VALUES
    (1,301,'urgent','2020-11-29T21:00Z','2020-11-29T22:00Z'),
    (1,301,'urgent','2020-11-29T23:00Z',NULL),
    (1,301,'complaint','2020-11-30T12:00Z',NULL),
    (1,302,'urgent','2020-11-30T21:00Z',NULL),
    (2,303,'urgent','2020-11-29T21:00Z',NULL);
 UPDATE chats SET awaiting_reply_since=NOW()-INTERVAL '1 day' WHERE id IN (301,302);
 INSERT INTO account_daily_stats(account_id,day,active_chats) VALUES (10,'2020-12-01',55);`
	if _, err := db.ExecContext(ctx, fixture); err != nil {
		t.Fatal(err)
	}
	stats := postgres.NewAccountDailyStatsStorage(db)
	from := time.Date(2020, 11, 30, 0, 0, 0, 0, time.UTC)
	to := from
	f := domain.MetricFilters{Statuses: []string{"negotiation", "new_lead"}, TagIDs: []int64{401, 402},
		AlertTypes: []string{"negative", "urgent"}, IncludeCurrentOverdue: true}
	groups := func(group string) *domain.MetricGroups {
		t.Helper()
		rows, err := stats.GetMetricGroups(ctx, 1, from, to, group, f)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	chats := func(group, key string, metric domain.MetricKey, want ...int64) {
		t.Helper()
		rows, err := stats.GetMetricChats(ctx, 1, domain.MetricChatQuery{From: from, To: to, Filters: f,
			GroupBy: group, GroupKey: key, Metrics: []domain.MetricKey{metric}, Limit: 51})
		if err != nil {
			t.Fatal(err)
		}
		var ids []int64
		for _, row := range rows {
			ids = append(ids, row.ChatID)
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("%s/%s/%s %+v: got %v, want %v", group, key, metric, f, ids, want)
		}
	}

	if r := groups("tag"); len(r.Groups) != 2 || r.Total.MessagesOut != 1 || r.Total.AvgResponseSeconds != 60 || r.Total.UnansweredChats != 1 {
		t.Fatalf("overlapping tags, alerts or transfer: %+v", r)
	}
	if r := groups("alert_type"); len(r.Groups) != 1 || r.Groups[0].Key != "urgent" || r.Total.AlertsCount != 2 {
		t.Fatalf("alert events including resolved: %+v", r)
	}
	chats("alert_type", "urgent", domain.MetricAlertsCount, 301)
	chats("alert_type", "complaint", domain.MetricAlertsCount)
	f.TagIDs = []int64{402}
	if r := groups("tag"); len(r.Groups) != 1 || r.Groups[0].Key != "402" {
		t.Fatalf("unexpected tag: %+v", r)
	}
	chats("tag", "401", domain.MetricMessagesOut)
	chats("tag", "402", domain.MetricMessagesOut, 301)
	f.EmployeeIDs = []int64{3}
	f.AccountIDs = []int64{10}
	rows, err := stats.GetEmployeeMetrics(ctx, 1, from, to, f)
	if err != nil || len(rows.Assignments) != 1 || rows.Assignments[0].AvgResponseSeconds != 60 ||
		rows.Total.MessagesOut != 1 || rows.Total.UnansweredChats != 1 {
		t.Fatalf("assignment: %+v %v", rows, err)
	}
	chats("employee", "3", domain.MetricAvgResponseTime, 301)
	chats("employee", "1", domain.MetricAvgResponseTime)
	f.Statuses = []string{"new_lead"}
	chats("none", "", domain.MetricTotalMessages)
	if r := groups("none"); r.Total.AlertsCount != 0 {
		t.Fatalf("status mismatch: %+v", r)
	}
	f = domain.MetricFilters{TagIDs: []int64{401, 402}}
	chats("none", "", domain.MetricTotalMessages, 301)
	f = domain.MetricFilters{TagIDs: []int64{404}}
	chats("none", "", domain.MetricTotalMessages)
	f = domain.MetricFilters{AlertTypes: []string{"urgent"}}
	chats("none", "", domain.MetricTotalMessages, 301)
	to = from.AddDate(0, 0, 1)
	f = domain.MetricFilters{Statuses: []string{"new_lead"}}
	chats("none", "", domain.MetricActiveChats, 302)
	from = from.AddDate(0, 0, -1)
	f.Statuses = []string{"negotiation", "new_lead"}
	chats("none", "", domain.MetricTotalMessages, 301, 302)
	f.Statuses = []string{"negotiation"}
	if r := groups("status"); r.Total.NewContacts != 0 || r.Total.MessagesIn != 1 {
		t.Fatalf("filtered first contact: %+v", r)
	}
	rows, err = stats.GetEmployeeMetrics(ctx, 1, from, to, f)
	if err != nil || rows.Total.NewContacts != 0 || rows.Total.MessagesIn != 1 {
		t.Fatalf("filtered employee contacts: %+v %v", rows, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO chat_tags(chat_id,tag_id) VALUES(301,403)`); err != nil {
		t.Fatal(err)
	}
	chats("none", "", domain.MetricTotalMessages)
	if r := groups("alert_type"); r.Total.AlertsCount != 0 {
		t.Fatalf("personal chat: %+v", r)
	}
}
