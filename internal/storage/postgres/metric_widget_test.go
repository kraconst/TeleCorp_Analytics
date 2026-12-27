package postgres_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
)

func newMetricWidgetTestDB(t *testing.T) (context.Context, *sqlx.DB, func(string)) {
	t.Helper()
	ctx, db := newTelegramSyncTestDB(t)
	apply := func(name, direction string) {
		t.Helper()
		script, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", name+"."+direction+".sql"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, string(script)); err != nil {
			t.Fatal(err)
		}
	}
	migrate := func(direction string) {
		t.Helper()
		if direction == "down" {
			apply("000026_metric_notifications", direction)
		}
		apply("000025_custom_metrics", direction)
		if direction == "up" {
			apply("000026_metric_notifications", direction)
		}
	}
	migrate("up")
	return ctx, db, migrate
}

func TestMetricWidgetStoragePostgres(t *testing.T) {
	ctx, db, migrate := newMetricWidgetTestDB(t)
	repo := postgres.NewAccountDailyStatsStorage(db)
	owner := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 1, Role: domain.RoleOwner})
	other := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 2, Role: domain.RoleOwner})
	managerID := int64(1)
	manager := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 1, Role: domain.RoleManager, EmployeeID: &managerID})
	query := domain.MetricWidgetQuery{
		From: "2026-12-01", To: "2026-12-02", GroupBy: "employee",
		Filters:   &domain.MetricFilters{AccountIDs: []int64{10}},
		Threshold: &domain.MetricThreshold{Op: domain.MetricGreaterThan, Value: 0.5},
		Formula: &domain.MetricFormula{Op: domain.MetricDivide,
			Left:  &domain.MetricFormula{Metric: domain.MetricMessagesOut},
			Right: &domain.MetricFormula{Metric: domain.MetricMessagesIn}},
	}
	w := domain.MetricWidget{CompanyID: 1, Position: 3, ChartType: "table", Title: "Доля", Query: query}
	if _, err := repo.CreateMetricWidget(manager, w); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("manager create: %v", err)
	}
	if _, err := repo.ListMetricWidgets(owner, 2); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("foreign company: %v", err)
	}
	first, err := repo.CreateMetricWidget(owner, w)
	if err != nil || first.ID == 0 || first.CreatedAt.IsZero() || !reflect.DeepEqual(first.Query, query) {
		t.Fatalf("create: %+v, %v", first, err)
	}
	second, err := repo.CreateMetricWidget(owner, w)
	if err != nil {
		t.Fatal(err)
	}
	list, err := repo.ListMetricWidgets(owner, 1)
	if err != nil || len(list) != 2 || list[0].ID != first.ID || list[1].ID != second.ID {
		t.Fatalf("stable order: %+v, %v", list, err)
	}
	pos := 0
	patch := domain.MetricWidgetPatch{Position: &pos}
	if _, err := repo.UpdateMetricWidget(other, 2, first.ID, patch); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign patch: %v", err)
	}
	if err := repo.DeleteMetricWidget(other, 2, first.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign delete: %v", err)
	}
	updated, err := repo.UpdateMetricWidget(owner, 1, second.ID, patch)
	if err != nil || updated.Position != 0 || !reflect.DeepEqual(updated.Query, query) || !updated.CreatedAt.Equal(second.CreatedAt) {
		t.Fatalf("position patch: %+v, %v", updated, err)
	}
	replacement := domain.MetricWidgetQuery{From: query.From, To: query.To, Metric: domain.MetricTotalMessages}
	title, chart := "Всего", "kpi"
	if _, err := repo.UpdateMetricWidget(owner, 1, second.ID, domain.MetricWidgetPatch{
		Query: &replacement, Title: &title, ChartType: &chart,
	}); err != nil {
		t.Fatal(err)
	}
	list, err = repo.ListMetricWidgets(owner, 1)
	if err != nil || len(list) != 2 || list[0].ID != second.ID || list[0].Title != title ||
		list[0].ChartType != chart || !reflect.DeepEqual(list[0].Query, replacement) {
		t.Fatalf("replace query and reorder: %+v, %v", list, err)
	}
	if err := repo.DeleteMetricWidget(owner, 1, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO metric_widgets (company_id, title, chart_type, query_config)
		SELECT company_id, title, chart_type, query_config FROM metric_widgets CROSS JOIN generate_series(1, $1::int)`, domain.MaxMetricWidgets-2); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := repo.CreateMetricWidget(owner, w)
			results <- err
		}()
	}
	a, b := <-results, <-results
	if a == nil {
		a, b = b, a
	}
	if !errors.Is(a, domain.ErrValidation) || b != nil {
		t.Fatalf("last slot must admit exactly one creator: %v, %v", a, b)
	}
	if list, err := repo.ListMetricWidgets(other, 2); err != nil || list == nil || len(list) != 0 {
		t.Fatalf("foreign list: %+v, %v", list, err)
	}
	migrate("down")
	var dropped bool
	if err := db.GetContext(ctx, &dropped, `SELECT to_regclass('metric_widgets') IS NULL AND
		to_regclass('metric_notifications') IS NULL AND to_regclass('metric_notification_reads') IS NULL`); err != nil || !dropped {
		t.Fatalf("down migration: %v, %v", dropped, err)
	}
	migrate("up")
	if list, err := repo.ListMetricWidgets(owner, 1); err != nil || list == nil || len(list) != 0 {
		t.Fatalf("recreate: %+v, %v", list, err)
	}
}
