package usecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type historyRepo struct {
	mockAccountDailyStatsRepo
	calls   int
	filters domain.MetricFilters
	rows    map[string]domain.AssignmentMetrics
	err     error
}

func (r *historyRepo) GetMetricHistory(ctx context.Context, id int64, from, to time.Time, group string, filters domain.MetricFilters, alerts bool) (map[string]domain.AssignmentMetrics, error) {
	r.calls++
	r.filters = filters
	if _, ok := ctx.Deadline(); !ok || id != 71 || group != "none" || from.Location() != time.UTC || from.After(to) {
		return nil, errors.New("unexpected history scope")
	}
	return r.rows, r.err
}

func TestMetricHistoryMaxResponse(t *testing.T) {
	ctx := domain.WithAuthClaims(t.Context(), domain.AuthClaims{CompanyID: 71, Role: domain.RoleOwner, UserID: 2})
	repo := &historyRepo{rows: map[string]domain.AssignmentMetrics{
		"2024-02-27": {ResponseCount: 2, MaxResponseSeconds: 90},
		"2024-02-28": {ResponseCount: 1, MaxResponseSeconds: 0},
	}}
	uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
	from := time.Date(2024, 2, 27, 0, 0, 0, 0, time.UTC)
	input := usecase.MetricPreviewInput{From: from, To: from.AddDate(0, 0, 2), Metric: domain.MetricMaxResponseTime,
		Threshold: &domain.MetricThreshold{Op: domain.MetricGreaterThan, Value: 60}}
	got, err := uc.MetricHistory(ctx, 71, input)
	if err != nil || !repo.filters.IncludeMaxResponse || got.TriggeredDays != 1 || got.MissingDays != 1 ||
		*got.Days[0].Value != 90 || *got.Days[1].Value != 0 || got.Days[2].Value != nil {
		t.Fatalf("history %+v, %v", got, err)
	}
}

func TestMetricHistoryResponseMinimum(t *testing.T) {
	ctx := domain.WithAuthClaims(context.Background(), domain.AuthClaims{CompanyID: 71, Role: domain.RoleOwner, UserID: 2})
	repo := &historyRepo{rows: map[string]domain.AssignmentMetrics{
		"2024-02-27": {ResponseCount: 9, AvgResponseSeconds: 3601},
		"2024-02-28": {ResponseCount: 10, AvgResponseSeconds: 3601},
		"2024-02-29": {ResponseCount: 10, AvgResponseSeconds: 3600},
		"2024-03-01": {ResponseCount: 10},
	}}
	repo.getDashboardFunc = func(_ context.Context, _ int64, from, to time.Time) (*domain.DashboardStats, error) {
		stats := repo.rows[from.Format(time.DateOnly)]
		return &domain.DashboardStats{ResponseCount: stats.ResponseCount, AvgResponseTime: time.Duration(stats.AvgResponseSeconds) * time.Second}, nil
	}
	uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
	from := time.Date(2024, 2, 27, 1, 0, 0, 0, time.FixedZone("east", 3*3600))
	minimum := 10
	input := usecase.MetricPreviewInput{From: from, To: from.AddDate(0, 0, 4), ComparePrevious: true, Metric: domain.MetricAvgResponseTime,
		Threshold: &domain.MetricThreshold{Op: domain.MetricGreaterThan, Value: 3600, MinSample: &minimum}}
	got, err := uc.MetricHistory(ctx, 71, input)
	if err != nil || repo.calls != 1 || len(got.Days) != 5 || got.TriggeredDays != 1 || got.EvaluatedDays != 3 || got.InsufficientDays != 1 || got.MissingDays != 1 {
		t.Fatalf("history %+v, %v", got, err)
	}
	input.ComparePrevious = false
	for i, want := range []string{"insufficient", "triggered", "not_triggered", "not_triggered", "missing"} {
		input.From = from.AddDate(0, 0, i)
		input.To = input.From
		day := got.Days[i]
		preview, err := uc.PreviewMetric(ctx, 71, input)
		if err != nil || day.Status != want || day.Day != input.From.Format(time.DateOnly) || *day.SampleSize != repo.rows[day.Day].ResponseCount ||
			*preview.SampleSize != *day.SampleSize || preview.InsufficientSample != (want == "insufficient") || *preview.ThresholdTriggered != (want == "triggered") ||
			(day.Value == nil) != (want == "missing") {
			t.Fatalf("day %+v preview %+v, %v", day, preview, err)
		}
	}
	if input.Threshold.SampleMetric != "" {
		t.Fatal("mutated original threshold")
	}
}

func TestMetricHistoryRatioSample(t *testing.T) {
	ctx := domain.WithAuthClaims(context.Background(), domain.AuthClaims{CompanyID: 71, Role: domain.RoleOwner, UserID: 2})
	repo := &historyRepo{rows: map[string]domain.AssignmentMetrics{"2026-01-01": {MessagesIn: 10, MessagesOut: 9}}}
	uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	minimum := 10
	input := usecase.MetricPreviewInput{From: from, To: from.AddDate(0, 0, 365),
		Formula:   &domain.MetricFormula{Op: domain.MetricDivide, Left: &domain.MetricFormula{Metric: domain.MetricMessagesOut}, Right: &domain.MetricFormula{Metric: domain.MetricMessagesIn}},
		Threshold: &domain.MetricThreshold{Op: domain.MetricGreaterOrEqual, Value: 0.9, MinSample: &minimum}}
	got, err := uc.MetricHistory(ctx, 71, input)
	if err != nil || len(got.Days) != 366 || got.TriggeredDays != 1 || got.MissingDays != 365 || *got.Days[0].SampleSize != 10 {
		t.Fatalf("ratio: %v", err)
	}
	input.Threshold.SampleMetric = domain.MetricMessagesOut
	got, err = uc.MetricHistory(ctx, 71, input)
	if err != nil || got.TriggeredDays != 0 || got.InsufficientDays != 1 || *got.Days[0].SampleSize != 9 {
		t.Fatalf("explicit sample: %v", err)
	}
}

func TestMetricHistoryValidationAndScope(t *testing.T) {
	ctx := domain.WithAuthClaims(context.Background(), domain.AuthClaims{CompanyID: 71, Role: domain.RoleOwner, UserID: 2})
	repo := &historyRepo{err: domain.ErrNotFound}
	uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	minimum := 10
	valid := usecase.MetricPreviewInput{From: day, To: day, Metric: domain.MetricMessagesIn,
		Threshold: &domain.MetricThreshold{Op: domain.MetricGreaterThan, MinSample: &minimum}}
	for _, change := range []func(*usecase.MetricPreviewInput){
		func(i *usecase.MetricPreviewInput) { i.Threshold = nil },
		func(i *usecase.MetricPreviewInput) { i.Metric = domain.MetricUnansweredChats },
		func(i *usecase.MetricPreviewInput) {
			i.Metric = ""
			i.Formula = &domain.MetricFormula{Metric: domain.MetricUnansweredChats}
		},
		func(i *usecase.MetricPreviewInput) {
			i.Metric = ""
			i.Formula = &domain.MetricFormula{Op: domain.MetricAdd, Left: &domain.MetricFormula{Metric: domain.MetricMessagesIn}, Right: &domain.MetricFormula{Metric: domain.MetricMessagesOut}}
		},
		func(i *usecase.MetricPreviewInput) { i.Threshold.SampleMetric = domain.MetricMessagesOut },
		func(i *usecase.MetricPreviewInput) { i.Threshold.MinSample = new(int) },
		func(i *usecase.MetricPreviewInput) { i.To = day.AddDate(0, 0, 366) },
	} {
		input := valid
		threshold := *valid.Threshold
		input.Threshold = &threshold
		change(&input)
		if _, err := uc.MetricHistory(ctx, 71, input); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("bad query %+v: %v", input, err)
		}
	}
	if _, err := uc.MetricHistory(ctx, 72, valid); !errors.Is(err, domain.ErrForbidden) || repo.calls != 0 {
		t.Fatalf("scope: %v, calls %d", err, repo.calls)
	}
	if _, err := uc.MetricHistory(ctx, 71, valid); !errors.Is(err, domain.ErrNotFound) || repo.calls != 1 {
		t.Fatalf("query error: %v", err)
	}
}
