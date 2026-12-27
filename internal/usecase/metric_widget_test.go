package usecase_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type widgetRepoMock struct {
	mockAccountDailyStatsRepo
	t     *testing.T
	calls int
}

func (r *widgetRepoMock) record(ctx context.Context, companyID int64) {
	r.t.Helper()
	if _, ok := ctx.Deadline(); !ok || companyID != 71 {
		r.t.Fatalf("unexpected scope/deadline: %d %t", companyID, ok)
	}
	r.calls++
}

func (r *widgetRepoMock) ListMetricWidgets(ctx context.Context, companyID int64) ([]domain.MetricWidget, error) {
	r.record(ctx, companyID)
	return nil, nil
}

func (r *widgetRepoMock) CreateMetricWidget(ctx context.Context, w domain.MetricWidget) (*domain.MetricWidget, error) {
	r.record(ctx, w.CompanyID)
	return &w, nil
}

func (r *widgetRepoMock) UpdateMetricWidget(ctx context.Context, companyID, id int64, p domain.MetricWidgetPatch) (*domain.MetricWidget, error) {
	r.record(ctx, companyID)
	return &domain.MetricWidget{ID: id, CompanyID: companyID, Title: *p.Title}, nil
}

func (r *widgetRepoMock) DeleteMetricWidget(ctx context.Context, companyID, id int64) error {
	r.record(ctx, companyID)
	if id == 7 {
		return domain.ErrNotFound
	}
	return nil
}

func TestMetricWidgetCRUD(t *testing.T) {
	ctx := domain.WithAuthClaims(context.Background(), domain.AuthClaims{UserID: 8, CompanyID: 71, Role: domain.RoleOwner})
	repo := &widgetRepoMock{t: t}
	uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
	list, err := uc.ListMetricWidgets(ctx, 71)
	if err != nil || list == nil || len(list) != 0 {
		t.Fatalf("empty list: %v %v", list, err)
	}
	title := strings.Repeat("Я", 120)
	query := domain.MetricWidgetQuery{From: "2026-12-01", To: "2026-12-31", GroupBy: "week", Metric: domain.MetricMessagesIn, ComparePrevious: true}
	query.Filters = &domain.MetricFilters{TagIDs: []int64{3}, AlertTypes: []string{"no_reply"}, Statuses: []string{"negotiation"}}
	for _, chart := range []string{"kpi", "bar", "line", "table"} {
		w, err := uc.CreateMetricWidget(ctx, domain.MetricWidget{CompanyID: 71, Title: " " + title + " ", ChartType: chart, Query: query})
		if err != nil || w.Title != title || w.ChartType != chart || w.Query != query {
			t.Fatalf("unexpected widget: %+v %v", w, err)
		}
	}
	name := "  Новый  "
	w, err := uc.UpdateMetricWidget(ctx, 71, 42, domain.MetricWidgetPatch{Title: &name})
	if err != nil || w.ID != 42 || w.Title != "Новый" || name != "  Новый  " {
		t.Fatalf("unexpected update: %+v %v", w, err)
	}
	if err := uc.DeleteMetricWidget(ctx, 71, 42); err != nil {
		t.Fatal(err)
	}
	if err := uc.DeleteMetricWidget(ctx, 71, 7); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("delete: %v", err)
	}
}

func TestMetricWidgetRejectsInvalidRequestsAndScope(t *testing.T) {
	repo := &widgetRepoMock{t: t}
	uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
	w := domain.MetricWidget{CompanyID: 71, Title: "Test", ChartType: "bar", Query: domain.MetricWidgetQuery{
		From: "2026-12-01", To: "2026-12-31", Metric: domain.MetricTotalMessages}}
	for _, claims := range []domain.AuthClaims{
		{CompanyID: 72, UserID: 2, Role: domain.RoleOwner},
		{CompanyID: 71, UserID: 3, Role: domain.RoleManager},
	} {
		ctx := domain.WithAuthClaims(context.Background(), claims)
		_, listErr := uc.ListMetricWidgets(ctx, 71)
		_, createErr := uc.CreateMetricWidget(ctx, w)
		_, patchErr := uc.UpdateMetricWidget(ctx, 71, 42, domain.MetricWidgetPatch{Title: &w.Title})
		for _, err := range []error{listErr, createErr, patchErr, uc.DeleteMetricWidget(ctx, 71, 42)} {
			if !errors.Is(err, domain.ErrForbidden) {
				t.Fatalf("expected forbidden, got %v", err)
			}
		}
	}
	ctx := domain.WithAuthClaims(context.Background(), domain.AuthClaims{CompanyID: 71, Role: domain.RoleOwner, UserID: 2})
	for _, change := range []func(*domain.MetricWidget){
		func(w *domain.MetricWidget) { w.Title = "  " },
		func(w *domain.MetricWidget) { w.Title = strings.Repeat("Я", 121) },
		func(w *domain.MetricWidget) { w.ChartType = "pie" },
		func(w *domain.MetricWidget) { w.Position = -1 },
		func(w *domain.MetricWidget) { w.Query.From = "bad" },
		func(w *domain.MetricWidget) { w.Query.To = "2026-11-30" },
		func(w *domain.MetricWidget) { w.Query.GroupBy = "invalid" },
		func(w *domain.MetricWidget) { w.Query.GroupBy = "alert_type" },
		func(w *domain.MetricWidget) {
			w.Query.Metric = domain.MetricUnansweredChats
			w.Query.ComparePrevious = true
		},
		func(w *domain.MetricWidget) { w.Query.Filters = &domain.MetricFilters{AccountIDs: []int64{-1}} },
		func(w *domain.MetricWidget) {
			w.Query.Filters = &domain.MetricFilters{AlertTypes: []string{"personal_chat"}}
		},
		func(w *domain.MetricWidget) {
			w.Query.Formula = &domain.MetricFormula{Metric: domain.MetricMessagesOut}
		},
	} {
		bad := w
		change(&bad)
		if _, err := uc.CreateMetricWidget(ctx, bad); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("accepted invalid widget %+v: %v", bad, err)
		}
	}
	for _, patch := range []domain.MetricWidgetPatch{{}, {Query: &domain.MetricWidgetQuery{}}} {
		if _, err := uc.UpdateMetricWidget(ctx, 71, 42, patch); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("invalid patch: %v", err)
		}
	}
	if err := uc.DeleteMetricWidget(ctx, 71, 0); !errors.Is(err, domain.ErrValidation) || repo.calls != 0 {
		t.Fatalf("invalid delete %v, repository calls %d", err, repo.calls)
	}
}
