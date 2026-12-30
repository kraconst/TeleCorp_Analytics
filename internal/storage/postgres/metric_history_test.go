package postgres_test

import (
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
)

func TestMetricHistoryPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	const fixture = `
 INSERT INTO account_daily_stats(account_id,day,avg_response_time,response_count) VALUES
    (10,'2020-11-29',3700000000000,9),
    (10,'2020-11-30',3600000000000,9),(15,'2020-11-30',4600000000000,1),
    (20,'2020-11-30',0,100);
 INSERT INTO account_assignments(account_id,employee_id,from_time,to_time) VALUES
    (10,1,'2020-11-28T00:00Z','2020-11-29T21:00Z'),(10,3,'2020-11-29T21:00Z',NULL);
 INSERT INTO messages(chat_id,telegram_message_id,direction,sent_at) VALUES
    (301,1,'in','2020-11-29T20:59Z'),(301,2,'out','2020-11-29T21:00Z'),
    (302,1,'in','2020-11-29T21:01Z'),(303,1,'in','2020-11-29T21:02Z');
 INSERT INTO alerts(company_id,chat_id,type,created_at,resolved_at) VALUES
    (1,301,'urgent','2020-11-29T21:00Z','2020-11-29T22:00Z'),
    (1,301,'urgent','2020-11-29T23:00Z',NULL),(2,303,'urgent','2020-11-29T21:00Z',NULL);
 INSERT INTO tags(id,company_id,name,slug) VALUES
    (401,1,'A','a'),(402,1,'B','b'),(403,1,'Личный чат','личный-чат');
 INSERT INTO chat_tags(chat_id,tag_id) VALUES (301,401),(301,402);`
	if _, err := db.ExecContext(ctx, fixture); err != nil {
		t.Fatal(err)
	}
	stats := postgres.NewAccountDailyStatsStorage(db)
	from := time.Date(2020, 11, 29, 0, 0, 0, 0, time.UTC)
	get := func(group string, f domain.MetricFilters, alerts bool) map[string]domain.AssignmentMetrics {
		t.Helper()
		rows, err := stats.GetMetricHistory(ctx, 1, from, from.AddDate(0, 0, 2), group, f, alerts)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	const first, second = "2020-11-29", "2020-11-30"
	all := domain.MetricFilters{}
	rows := get("none", all, false)
	if len(rows) != 2 || rows[first].ResponseCount != 9 || rows[second].ResponseCount != 10 ||
		rows[second].AvgResponseSeconds != 3700 {
		t.Fatalf("weighted daily samples: %+v", rows)
	}
	rows = get("none", domain.MetricFilters{IncludeMaxResponse: true}, false)
	if rows[first].ResponseCount != 0 || rows[second].ResponseCount != 1 || rows[second].MaxResponseSeconds != 60 {
		t.Fatalf("maximum must come from measured replies on their local day, not cached averages: %+v", rows)
	}
	rows = get("tag", all, false)
	if rows[first].NewContacts != 1 || rows[second].MessagesOut != 1 || rows[second].ActiveChats != 2 {
		t.Fatalf("unique working chats and contacts: %+v", rows)
	}
	rows = get("employee", all, false)
	if rows[second].MessagesIn != 0 || rows[second].ActiveChats != 1 {
		t.Fatalf("employee scope: %+v", rows)
	}
	f := domain.MetricFilters{AlertTypes: []string{"urgent"}, TagIDs: []int64{401, 402}}
	rows = get("none", f, false)
	if len(rows) != 1 || rows[second].ResponseCount != 1 || rows[second].AvgResponseSeconds != 60 ||
		rows[second].NewContacts != 0 {
		t.Fatalf("same-day alert filter and cross-midnight reply: %+v", rows)
	}
	f.EmployeeIDs = []int64{3}
	if r := get("employee", f, false); r[second].ResponseCount != 1 {
		t.Fatalf("transfer boundary: %+v", r)
	}
	if r := get("alert_type", f, true); len(r) != 1 || r[second].AlertsCount != 2 {
		t.Fatalf("closed and open alerts: %+v", r)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO chat_tags(chat_id,tag_id) VALUES(301,403)"); err != nil {
		t.Fatal(err)
	}
	rows = get("none", all, false)
	if len(rows) != 1 || rows[second].MessagesIn != 1 || rows[second].ResponseCount != 0 {
		t.Fatalf("rebuild without personal chat: %+v", rows)
	}
	if r := get("none", all, true); len(r) != 0 {
		t.Fatalf("personal alerts: %+v", r)
	}
}
