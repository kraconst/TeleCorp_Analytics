package postgres_test

import (
	"errors"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
)

func TestMetricGroupsPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	const fixture = `
 INSERT INTO account_assignments (account_id,employee_id,from_time,to_time) VALUES
    (10,1,'2020-11-28T00:00Z','2020-11-29T21:00Z'),
    (10,3,'2020-11-29T21:00Z',NULL);
 INSERT INTO messages (chat_id,telegram_message_id,direction,sent_at) VALUES
    (301,1,'in','2020-11-28T20:59Z'),
    (301,2,'out','2020-11-28T21:00Z'),
    (301,3,'in','2020-11-29T20:58Z'),
    (301,4,'out','2020-11-29T21:00Z'),
    (301,5,'in','2020-12-01T21:00Z'),
    (302,1,'in','2020-11-29T19:00Z'),
    (303,1,'in','2020-11-29T19:00Z');
 INSERT INTO tags (id,company_id,name,slug) VALUES
    (401,1,'A','a'),(402,1,'B','b'),(403,1,'Личный чат','личный-чат');
 INSERT INTO chat_tags (chat_id,tag_id,source,state) VALUES
    (301,401,'manual','active'),(301,402,'auto','active'),(302,401,'auto','muted');
 INSERT INTO alerts (company_id,chat_id,type,created_at,resolved_at) VALUES
    (1,301,'urgent','2020-11-28T20:59Z','2020-11-29T09:00Z'),
    (1,301,'complaint','2020-11-29T21:00Z','2020-12-05T12:00Z'),
    (1,302,'urgent','2020-11-29T12:00Z',NULL),
    (2,303,'urgent','2020-11-29T12:00Z',NULL),
    (1,301,'negative','2020-12-01T21:00Z',NULL);
 UPDATE chats SET awaiting_reply_since=NOW()-INTERVAL '1 day' WHERE id IN (302,303);`
	if _, err := db.ExecContext(ctx, fixture); err != nil {
		t.Fatal(err)
	}
	stats := postgres.NewAccountDailyStatsStorage(db)
	from := time.Date(2020, 11, 29, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 2)
	get := func(group string, filters domain.MetricFilters) *domain.MetricGroups {
		t.Helper()
		rows, err := stats.GetMetricGroups(ctx, 1, from, to, group, filters)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	all := domain.MetricFilters{IncludeCurrentOverdue: true}
	population := domain.MetricFilters{IncludeCurrentChats: true, IncludeCurrentOverdue: true}
	if total := get("none", population).Total; total.TotalChats != 2 || total.UnansweredChats != 1 {
		t.Fatalf("current working chat population: %+v", total)
	}
	if tags := get("tag", population); len(tags.Groups) != 3 || tags.Total.TotalChats != 2 ||
		tags.Groups[0].Stats.TotalChats != 1 || tags.Groups[1].Stats.TotalChats != 1 || tags.Groups[2].Stats.UnansweredChats != 1 {
		t.Fatalf("overlapping tags must not inflate the denominator: %+v", tags)
	}
	if total := get("none", domain.MetricFilters{IncludeMaxResponse: true}).Total; total.MaxResponseSeconds != 120 || total.ResponseCount != 2 {
		t.Fatalf("maximum across days: %+v", total)
	}
	days := get("day", all)
	if len(days.Groups) != 3 || days.Groups[0].Key != "2020-11-29" || days.Groups[0].Stats.AvgResponseSeconds != 60 || days.Groups[1].Stats.AvgResponseSeconds != 120 || days.Groups[2].Stats != (domain.AssignmentMetrics{}) || days.Total.AvgResponseSeconds != 90 || days.Total.MessagesIn != 2 || days.Total.ActiveChats != 2 || days.Total.NewContacts != 1 || days.Total.UnansweredChats != 0 {
		t.Fatalf("local calendar and daily peak: %+v", days)
	}
	weeks := get("week", all)
	if len(weeks.Groups) != 2 || weeks.Groups[0].Key != "2020-11-23" || weeks.Groups[1].Key != "2020-11-30" || weeks.Groups[1].Stats.MessagesOut != 1 || weeks.Total != days.Total {
		t.Fatalf("Monday boundary: %+v", weeks)
	}
	tags := get("tag", all)
	if len(tags.Groups) != 3 || tags.Groups[0].Label != "A" || tags.Groups[1].Label != "B" || tags.Groups[2].Key != "untagged" || tags.Groups[2].Stats.UnansweredChats != 1 || tags.Groups[0].Stats.MessagesOut != 2 || tags.Groups[1].Stats.MessagesOut != 2 || tags.Total.MessagesOut != 2 || tags.Total.ResponseCount != 2 {
		t.Fatalf("overlapping tags or muted tags: %+v", tags)
	}
	filtered := domain.MetricFilters{EmployeeIDs: []int64{3}, AccountIDs: []int64{10}}
	accounts := get("account", filtered)
	if len(accounts.Groups) != 1 || accounts.Groups[0].Key != "10" || accounts.Total.MessagesOut != 1 || accounts.Total.MessagesIn != 0 || accounts.Total.AvgResponseSeconds != 120 {
		t.Fatalf("assignment boundary: %+v", accounts)
	}
	alerts := get("alert_type", filtered)
	if len(alerts.Groups) != 1 || alerts.Groups[0].Key != "complaint" || alerts.Total.AlertsCount != 1 || get("none", all).Total.AlertsCount != 2 {
		t.Fatalf("alert creation time, tenant and filters: %+v", alerts)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO chat_tags(chat_id,tag_id) VALUES(302,403)`); err != nil {
		t.Fatal(err)
	}
	statuses := get("status", all)
	if total := get("none", population).Total; total.TotalChats != 1 || total.UnansweredChats != 0 {
		t.Fatalf("personal chats must not count toward either part of overdue share: %+v", total)
	}
	if len(statuses.Groups) != 1 || statuses.Groups[0].Key != "negotiation" || statuses.Total.NewContacts != 0 || statuses.Total.UnansweredChats != 0 || get("none", all).Total.AlertsCount != 1 {
		t.Fatalf("personal exclusion: %+v", statuses)
	}
	if _, err := stats.GetMetricGroups(ctx, 1, from, from.AddDate(0, 0, 200), "day", all); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected calendar limit, got %v", err)
	}
}
