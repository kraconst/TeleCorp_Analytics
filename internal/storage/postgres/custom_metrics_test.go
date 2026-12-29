package postgres_test

import (
	"errors"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
)

func TestEmployeeMessageCountsRepeatedMidnightPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	// Havana observed midnight at both 04:00 UTC and 05:00 UTC.
	if _, err := db.ExecContext(ctx, `
		UPDATE companies SET timezone = 'America/Havana' WHERE id = 1;
		INSERT INTO account_assignments (account_id, employee_id, from_time)
			VALUES (10, 1, '2020-10-30T00:00Z');
		INSERT INTO messages (chat_id, telegram_message_id, direction, sent_at) VALUES
			(301, 1, 'in',  '2020-11-01T03:59Z'),
			(301, 2, 'in',  '2020-11-01T04:00Z'),
			(301, 3, 'out', '2020-11-01T05:00Z'),
			(301, 4, 'out', '2020-11-02T05:00Z')`); err != nil {
		t.Fatal(err)
	}
	stats := postgres.NewAccountDailyStatsStorage(db)
	day := time.Date(2020, 11, 1, 0, 0, 0, 0, time.UTC)
	for _, countsOnly := range []bool{false, true} {
		rows, err := stats.GetEmployeeMetrics(ctx, 1, day, day, domain.MetricFilters{MessageCountsOnly: countsOnly})
		if err != nil {
			t.Fatal(err)
		}
		if rows.Total.MessagesIn != 1 || rows.Total.MessagesOut != 1 || len(rows.Employees) != 1 ||
			rows.Employees[0].EmployeeID != 1 || rows.Employees[0].MessagesIn != 1 || rows.Employees[0].MessagesOut != 1 {
			t.Fatalf("expected both midnights only (countsOnly=%t): %+v", countsOnly, rows)
		}
	}
}

func TestMetricsFirstMidnightAssignmentPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	if _, err := db.ExecContext(ctx, `
		UPDATE companies SET timezone = 'America/Havana' WHERE id = 1;
		INSERT INTO account_assignments (account_id, employee_id, from_time, to_time)
			VALUES (10, 1, '2020-10-30T00:00Z', '2020-11-01T04:45Z');
		INSERT INTO messages (chat_id, telegram_message_id, direction, sent_at)
			VALUES (301, 1, 'in', '2020-11-01T04:15Z');
		INSERT INTO alerts (company_id, chat_id, type, created_at)
			VALUES (1, 301, 'urgent', '2020-11-01T04:15Z')`); err != nil {
		t.Fatal(err)
	}
	stats := postgres.NewAccountDailyStatsStorage(db)
	day := time.Date(2020, 11, 1, 0, 0, 0, 0, time.UTC)
	f := domain.MetricFilters{AlertTypes: []string{"urgent"}}
	for _, countsOnly := range []bool{true, false} {
		f.MessageCountsOnly = countsOnly
		rows, err := stats.GetEmployeeMetrics(ctx, 1, day, day, f)
		if err != nil || len(rows.Employees) != 1 || rows.Total.MessagesIn != 1 || (!countsOnly && rows.Total.NewContacts != 1) {
			t.Fatalf("first midnight (countsOnly=%t): %+v, %v", countsOnly, rows, err)
		}
	}
	history, err := stats.GetMetricHistory(ctx, 1, day, day, "employee", f, false)
	if err != nil || history["2020-11-01"].MessagesIn != 1 || history["2020-11-01"].NewContacts != 1 {
		t.Fatalf("filtered history: %+v, %v", history, err)
	}
	history, err = stats.GetMetricHistory(ctx, 1, day.AddDate(0, 0, -1), day, "alert_type", f, true)
	if err != nil || len(history) != 1 || history["2020-11-01"].AlertsCount != 1 {
		t.Fatalf("alert history: %+v, %v", history, err)
	}
	prev := day.AddDate(0, 0, -1)
	history, err = stats.GetMetricHistory(ctx, 1, prev, prev, "alert_type", f, true)
	if err != nil || len(history) != 0 {
		t.Fatalf("previous day: %+v, %v", history, err)
	}
}

func TestEmployeeMetricsAssignmentPeriodsPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	const fixture = `
		UPDATE employees SET is_active = false WHERE id = 3;
		INSERT INTO account_assignments (account_id, employee_id, from_time, to_time) VALUES
			(10, 1, '2020-12-01T19:00Z', '2020-12-01T21:03Z'),
			(10, 3, '2020-12-01T21:03Z', '2020-12-01T21:04Z'),
			(10, 1, '2020-12-01T21:04Z', NULL),
			(15, 3, '2020-12-01T19:00Z', '2020-12-02T12:00Z'),
			(20, 2, '2020-12-01T19:00Z', NULL);
		INSERT INTO tags (id, company_id, name, slug) VALUES (401, 1, 'Личный чат', 'личный-чат');
		INSERT INTO chat_tags (chat_id, tag_id, source, state) VALUES (302, 401, 'manual', 'active');
		UPDATE chats SET awaiting_reply_since = NOW() - INTERVAL '1 day' WHERE id IN (301,302,303);
		INSERT INTO messages (chat_id, telegram_message_id, direction, sent_at) VALUES
			(301, 1, 'in',  '2020-12-01T20:59Z'),
			(301, 2, 'in',  '2020-12-01T21:00Z'),
			(301, 3, 'out', '2020-12-01T21:03Z'),
			(301, 4, 'in',  '2020-12-01T21:04Z'),
			(301, 5, 'out', '2020-12-01T21:04Z'),
			(301, 6, 'in',  '2020-12-02T21:00Z'),
			(302, 1, 'in',  '2020-12-01T21:15Z'),
			(303, 1, 'in',  '2020-12-01T21:15Z');`
	if _, err := db.ExecContext(ctx, fixture); err != nil {
		t.Fatal(err)
	}
	stats := postgres.NewAccountDailyStatsStorage(db)
	day := time.Date(2020, 12, 2, 0, 0, 0, 0, time.UTC) // Moscow midnight is 21:00 UTC.
	get := func(filters domain.MetricFilters) *domain.EmployeeMetricRows {
		t.Helper()
		rows, err := stats.GetEmployeeMetrics(ctx, 1, day, day, filters)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}

	all := get(domain.MetricFilters{})
	// Compare the count-only path with the full calculation, including empty groups.
	check := func(got, want domain.AssignmentMetrics) {
		t.Helper()
		if got.EmployeeID != want.EmployeeID || got.EmployeeName != want.EmployeeName ||
			got.MessagesIn != want.MessagesIn || got.MessagesOut != want.MessagesOut {
			t.Fatalf("counts %+v differ from full metrics %+v", got, want)
		}
	}
	for _, f := range []domain.MetricFilters{
		{},
		{AccountIDs: []int64{10, 15}, EmployeeIDs: []int64{3}},
		{AccountIDs: []int64{15, 20}},
		{TagIDs: []int64{401}},
		{EmployeeIDs: []int64{2}},
	} {
		full := get(f)
		f.MessageCountsOnly = true
		counts := get(f)
		if len(counts.Employees) != len(full.Employees) || len(counts.Assignments) != 0 || counts.Total.ResponseCount != 0 {
			t.Fatalf("unexpected count-only rows for %+v: %+v", f, counts)
		}
		check(counts.Total, full.Total)
		for i, employee := range counts.Employees {
			check(employee, full.Employees[i])
		}
	}
	if len(all.Employees) != 2 || len(all.Assignments) != 0 || all.Total.MessagesIn != 2 ||
		all.Total.MessagesOut != 2 || all.Total.ActiveChats != 1 || all.Total.NewContacts != 0 ||
		all.Total.ResponseCount != 2 || all.Total.AvgResponseSeconds != 120 || all.Total.MaxResponseSeconds != 240 || all.Total.UnansweredChats != 1 {
		t.Fatalf("working events across assignments: %+v", all)
	}
	if a := all.Employees[0]; a.EmployeeID != 1 || a.MessagesIn != 2 || a.MessagesOut != 1 ||
		a.ActiveChats != 1 || a.ResponseCount != 1 || a.AvgResponseSeconds != 0 || a.MaxResponseSeconds != 0 || a.UnansweredChats != 1 {
		t.Fatalf("returning assignee, including instantaneous reply: %+v", a)
	}
	one := get(domain.MetricFilters{AccountIDs: []int64{10}, MessageCountsOnly: true})
	if len(one.Assignments) != 3 || one.Assignments[0].ToTime != nil || one.Assignments[0].MessagesOut != 1 ||
		one.Assignments[1].ToTime == nil || !one.Assignments[1].ToTime.Equal(one.Assignments[0].FromTime) ||
		one.Assignments[1].EmployeeID != 3 || one.Assignments[1].MessagesOut != 1 ||
		one.Assignments[2].MessagesIn != 1 || one.Assignments[2].MessagesOut != 0 {
		t.Fatalf("periods in reverse order: %+v", one.Assignments)
	}
	left := get(domain.MetricFilters{AccountIDs: []int64{10}, EmployeeIDs: []int64{3}})
	if len(left.Employees) != 1 || len(left.Assignments) != 1 || left.Total.MessagesIn != 0 ||
		left.Total.ResponseCount != 1 || left.Total.AvgResponseSeconds != 240 || left.Total.MaxResponseSeconds != 240 || left.Total.UnansweredChats != 0 {
		t.Fatalf("reply at transfer boundary includes prior employee's incoming burst: %+v", left)
	}
	private := get(domain.MetricFilters{AccountIDs: []int64{15}})
	if len(private.Assignments) != 1 || private.Total.MessagesIn != 0 || private.Total.NewContacts != 0 {
		t.Fatalf("personal messages must not contribute to zero-activity assignment: %+v", private)
	}
	for _, f := range []domain.MetricFilters{{AccountIDs: []int64{20}}, {EmployeeIDs: []int64{2}}} {
		if other := get(f); len(other.Employees) != 0 || len(other.Assignments) != 0 || other.Total.MessagesIn != 0 {
			t.Fatalf("foreign filter exposed data: %+v", other)
		}
	}
	// A later transfer must not add a zero-activity employee to historical
	// series unless the query explicitly requests the current overdue snapshot.
	if _, err := db.ExecContext(ctx, `
		INSERT INTO employees (id, company_id, name) VALUES (4, 1, 'Current manager');
		UPDATE accounts SET employee_id = 4 WHERE id = 10;
		UPDATE account_assignments SET to_time = '2020-12-03T12:00Z' WHERE account_id = 10 AND to_time IS NULL;
		INSERT INTO account_assignments (account_id, employee_id, from_time) VALUES (10, 4, '2020-12-03T12:00Z')`); err != nil {
		t.Fatal(err)
	}
	historical := get(domain.MetricFilters{AccountIDs: []int64{10}})
	if len(historical.Employees) != 2 || len(historical.Assignments) != 3 || historical.Total.UnansweredChats != 0 {
		t.Fatalf("current assignee leaked into historical query: %+v", historical)
	}
	current := get(domain.MetricFilters{AccountIDs: []int64{10}, IncludeCurrentOverdue: true})
	if len(current.Employees) != 3 || len(current.Assignments) != 4 || current.Total.UnansweredChats != 1 ||
		current.Assignments[0].EmployeeID != 4 || current.Assignments[0].UnansweredChats != 1 ||
		current.Employees[2].EmployeeID != 4 || current.Employees[2].UnansweredChats != 1 ||
		current.Total.MessagesIn != 2 || current.Total.MessagesOut != 2 {
		t.Fatalf("explicit current snapshot missing or changed historical counts: %+v", current)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO chats (id,account_id,contact_id) VALUES (304,10,102)`); err != nil {
		t.Fatal(err)
	}
	current = get(domain.MetricFilters{AccountIDs: []int64{10}, IncludeCurrentChats: true, IncludeCurrentOverdue: true})
	if current.Total.TotalChats != 2 || current.Total.UnansweredChats != 1 || current.Total.ActiveChats != 1 ||
		len(current.Assignments) != 4 || current.Assignments[0].TotalChats != 2 || current.Assignments[1].TotalChats != 0 ||
		current.Assignments[2].MaxResponseSeconds != 240 {
		t.Fatalf("snapshot must include silent chats only for current assignee, maxima belong to respondent: %+v", current)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO account_assignments (account_id, employee_id, from_time, to_time)
		VALUES (10, 3, '2020-12-01T21:01Z', '2020-12-01T21:02Z')`); err != nil {
		t.Fatal(err)
	}
	for _, f := range []domain.MetricFilters{{}, {MessageCountsOnly: true, EmployeeIDs: []int64{1}}} {
		if _, err := stats.GetEmployeeMetrics(ctx, 1, day, day, f); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("overlapping history must not double-count: %v", err)
		}
	}
}
