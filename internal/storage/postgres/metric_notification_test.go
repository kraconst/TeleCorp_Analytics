package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
)

func TestMetricNotificationsPostgres(t *testing.T) {
	ctx, db, _ := newMetricWidgetTestDB(t)
	if _, err := db.ExecContext(ctx, `INSERT INTO users (id,company_id,email,password_hash,role) VALUES
  (1,1,'a@example.test','test','owner'),(2,1,'b@example.test','test','owner'),(3,2,'c@example.test','test','owner')`); err != nil {
		t.Fatal(err)
	}
	repo := postgres.NewAccountDailyStatsStorage(db)
	owner := func(company, user int64) context.Context {
		return domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: company, UserID: user, Role: domain.RoleOwner})
	}
	first, second, foreign := owner(1, 1), owner(1, 2), owner(2, 3)
	employeeID := int64(1)
	manager := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 1, UserID: 1, Role: domain.RoleManager, EmployeeID: &employeeID})
	for _, denied := range []context.Context{second, foreign, manager} {
		if _, err := repo.ListMetricNotifications(denied, 1, 1, 0, 10); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("invalid reader: %v", err)
		}
		if err := repo.MarkMetricNotificationsRead(denied, 1, 1, 1); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("invalid mark read: %v", err)
		}
	}
	if _, err := repo.ListMetricWatches(first, 0, 1); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("system scan: %v", err)
	}
	create := func(company int64, notify bool) *domain.MetricWidget {
		t.Helper()
		w, err := repo.CreateMetricWidget(ctx, domain.MetricWidget{CompanyID: company, Title: "Messages", ChartType: "kpi", Query: domain.MetricWidgetQuery{
			From: "2026-12-01", To: "2026-12-02", Metric: domain.MetricTotalMessages,
			Filters:   &domain.MetricFilters{AccountIDs: []int64{10, 15}, AlertTypes: []string{"urgent", "negative"}},
			Threshold: &domain.MetricThreshold{Op: domain.MetricGreaterThan, Value: 5, Notify: notify},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	create(1, false)
	w := create(1, true)
	other := create(2, true)
	watches, err := repo.ListMetricWatches(ctx, 0, 1)
	if err != nil || len(watches) != 1 || watches[0].Widget.ID != w.ID || watches[0].Timezone != "Europe/Moscow" {
		t.Fatalf("watch: %+v %v", watches, err)
	}
	watch := watches[0]
	watches, err = repo.ListMetricWatches(ctx, w.ID, 1)
	if err != nil || len(watches) != 1 || watches[0].Widget.ID != other.ID || watches[0].Timezone != "UTC" {
		t.Fatalf("watch cursor: %+v %v", watches, err)
	}
	sample := 7
	n := &domain.MetricNotification{WidgetID: w.ID, Title: w.Title, Day: "2026-12-02", Unit: "count", Op: domain.MetricGreaterThan, Threshold: 5, Value: 7, SampleSize: &sample}
	base := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := repo.RecordMetricCheck(first, watch, base, n); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("system write: %v", err)
	}
	type result struct {
		created bool
		err     error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() { created, err := repo.RecordMetricCheck(ctx, watch, base, n); results <- result{created, err} }()
	}
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.created == b.created {
		t.Fatalf("concurrent breach: %+v %+v", a, b)
	}
	check := func(offset int, event *domain.MetricNotification, want bool) {
		t.Helper()
		created, err := repo.RecordMetricCheck(ctx, watch, base.Add(time.Duration(offset)*time.Minute), event)
		if err != nil || created != want {
			t.Fatalf("check %d: %v %v", offset, created, err)
		}
	}
	check(15, n, false)
	check(10, nil, false)
	page := func(reader context.Context, company, user, before int64, wantUnread, wantLen int) *domain.MetricNotificationPage {
		t.Helper()
		p, err := repo.ListMetricNotifications(reader, company, user, before, 1)
		if err != nil || p.Items == nil || p.Unread != wantUnread || len(p.Items) != wantLen {
			t.Fatalf("page: %+v %v", p, err)
		}
		return p
	}
	page(foreign, 2, 3, 0, 0, 0)
	initial := page(first, 1, 1, 0, 1, 1).Items[0]
	if initial.Read || initial.ResolvedAt != nil || initial.Day != n.Day || initial.SampleSize == nil || *initial.SampleSize != sample || !initial.CreatedAt.Equal(base) {
		t.Fatalf("snapshot: %+v", initial)
	}
	title := "Renamed"
	renamed, err := repo.UpdateMetricWidget(first, 1, w.ID, domain.MetricWidgetPatch{Title: &title, Query: &w.Query})
	if err != nil {
		t.Fatal(err)
	}
	check(25, nil, false) // old widget revision must not resolve the breach
	watch.Widget = *renamed
	check(30, n, false)
	w.Query.From, w.Query.To = "2026-11-01", "2026-11-30"
	w.Query.ComparePrevious = true
	w.Query.GroupBy = "none"
	w.Query.Filters = &domain.MetricFilters{AccountIDs: []int64{15, 10}, AlertTypes: []string{"negative", "urgent"}}
	period, err := repo.UpdateMetricWidget(first, 1, w.ID, domain.MetricWidgetPatch{Query: &w.Query})
	if err != nil {
		t.Fatal(err)
	}
	watch.Widget = *period
	check(35, n, false)
	if item := page(first, 1, 1, 0, 1, 1).Items[0]; item.ID != initial.ID || item.ResolvedAt != nil {
		t.Fatalf("equivalent query interrupted the breach: %+v", item)
	}
	check(45, nil, false)
	check(60, n, true)
	latest := page(first, 1, 1, 0, 2, 1)
	if latest.NextBeforeID != latest.Items[0].ID || latest.Items[0].Title != title {
		t.Fatalf("latest: %+v", latest)
	}
	old := page(first, 1, 1, latest.NextBeforeID, 2, 1)
	if old.Items[0].ID != initial.ID || old.Items[0].ResolvedAt == nil || old.Items[0].Title != w.Title || old.NextBeforeID != 0 {
		t.Fatalf("old: %+v", old)
	}
	for range 2 {
		if err := repo.MarkMetricNotificationsRead(first, 1, 1, initial.ID); err != nil {
			t.Fatal(err)
		}
		if err := repo.MarkMetricNotificationsRead(ctx, 1, 0, latest.NextBeforeID); err != nil {
			t.Fatal(err)
		}
	}
	page(ctx, 1, 0, 0, 0, 1)
	page(second, 1, 2, 0, 2, 1)
	if !page(first, 1, 1, latest.NextBeforeID, 1, 1).Items[0].Read || page(first, 1, 1, 0, 1, 1).Items[0].Read {
		t.Fatal("read cursor crossed newer notification")
	}
	w.Query.Threshold.Notify = false
	if _, err := repo.UpdateMetricWidget(first, 1, w.ID, domain.MetricWidgetPatch{Query: &w.Query}); err != nil {
		t.Fatal(err)
	}
	check(75, n, false)
	if page(first, 1, 1, 0, 1, 1).Items[0].ResolvedAt == nil {
		t.Fatal("disable did not resolve")
	}
	w.Query.Threshold.Notify = true
	enabled, err := repo.UpdateMetricWidget(first, 1, w.ID, domain.MetricWidgetPatch{Query: &w.Query})
	if err != nil {
		t.Fatal(err)
	}
	watch.Widget = *enabled
	check(90, n, true)
	if err := repo.DeleteMetricWidget(first, 1, w.ID); err != nil {
		t.Fatal(err)
	}
	check(105, n, false)
	if page(first, 1, 1, 0, 2, 1).Items[0].ResolvedAt == nil {
		t.Fatal("delete did not resolve")
	}
}
