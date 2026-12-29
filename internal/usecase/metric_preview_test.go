package usecase_test

import (
	"context"
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type groupedPreviewRepo struct {
	mockAccountDailyStatsRepo
	read func(context.Context, int64, time.Time, time.Time, string, domain.MetricFilters) (*domain.MetricGroups, error)
}

func (r *groupedPreviewRepo) GetMetricGroups(ctx context.Context, id int64, from, to time.Time, group string, filters domain.MetricFilters) (*domain.MetricGroups, error) {
	return r.read(ctx, id, from, to, group, filters)
}

func TestPreviewMetric_ChatPopulationAndMaximum(t *testing.T) {
	ctx := domain.WithAuthClaims(t.Context(), domain.AuthClaims{UserID: 2, CompanyID: 71, Role: domain.RoleOwner})
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	stats := domain.AssignmentMetrics{TotalChats: 8, UnansweredChats: 2, ResponseCount: 3, MaxResponseSeconds: 25.5}
	for _, tt := range []struct {
		key    domain.MetricKey
		unit   string
		value  float64
		sample int
	}{
		{domain.MetricMaxResponseTime, "seconds", 25.5, 3},
		{domain.MetricOverdueShare, "percent", 25, 8},
		{domain.MetricTotalChats, "count", 8, 8},
	} {
		t.Run(string(tt.key), func(t *testing.T) {
			calls := 0
			repo := &groupedPreviewRepo{read: func(_ context.Context, id int64, _, _ time.Time, by string, f domain.MetricFilters) (*domain.MetricGroups, error) {
				calls++
				if id != 71 || by != "none" || f.IncludeCurrentChats != (tt.key != domain.MetricMaxResponseTime) ||
					f.IncludeCurrentOverdue != (tt.key == domain.MetricOverdueShare) || f.IncludeMaxResponse != (tt.key == domain.MetricMaxResponseTime) {
					t.Fatalf("unexpected query: %d %s %+v", id, by, f)
				}
				if calls == 3 {
					return &domain.MetricGroups{}, nil
				}
				if calls > 3 {
					return nil, domain.ErrNotFound
				}
				return &domain.MetricGroups{Total: stats}, nil
			}}
			uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
			minimum := tt.sample
			input := usecase.MetricPreviewInput{From: day, To: day, Metric: tt.key, Threshold: &domain.MetricThreshold{
				Op: domain.MetricGreaterThan, Value: 0, MinSample: &minimum,
			}}
			if _, err := uc.PreviewMetric(ctx, 72, input); !errors.Is(err, domain.ErrForbidden) || calls != 0 {
				t.Fatalf("foreign scope, calls %d, err %v", calls, err)
			}
			got, err := uc.PreviewMetric(ctx, 71, input)
			if err != nil || got.Total == nil || *got.Total != tt.value || got.Unit != tt.unit || *got.SampleSize != tt.sample || !*got.ThresholdTriggered {
				t.Fatalf("preview: %+v, %v", got, err)
			}
			minimum++
			got, err = uc.PreviewMetric(ctx, 71, input)
			if err != nil || !got.InsufficientSample || *got.ThresholdTriggered {
				t.Fatalf("insufficient: %+v, %v", got, err)
			}
			got, err = uc.PreviewMetric(ctx, 71, input)
			if err != nil || *got.SampleSize != 0 || *got.ThresholdTriggered || (got.Total != nil) != (tt.key == domain.MetricTotalChats) || got.Total != nil && *got.Total != 0 {
				t.Fatalf("empty: %+v, %v", got, err)
			}
			if _, err := uc.PreviewMetric(ctx, 71, input); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("storage error: %v", err)
			}
		})
	}
}

func TestPreviewMetric_CurrentFormulaAndDrilldown(t *testing.T) {
	ctx := domain.WithAuthClaims(t.Context(), domain.AuthClaims{UserID: 2, CompanyID: 71, Role: domain.RoleOwner})
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	filters := &domain.MetricFilters{AccountIDs: []int64{18}}
	input := usecase.MetricPreviewInput{From: day, To: day, Filters: filters, Formula: &domain.MetricFormula{
		Op: domain.MetricDivide, Left: &domain.MetricFormula{Metric: domain.MetricMaxResponseTime},
		Right: &domain.MetricFormula{Metric: domain.MetricOverdueShare},
	}}
	check := func(f domain.MetricFilters) {
		if !f.IncludeCurrentChats || !f.IncludeCurrentOverdue || !f.IncludeMaxResponse || !slices.Equal(f.AccountIDs, filters.AccountIDs) {
			t.Fatalf("unexpected filters: %+v", f)
		}
	}
	uc := usecase.NewAccountDailyStatsUsecase(&employeePreviewRepo{read: func(_ context.Context, _ int64, _, _ time.Time, f domain.MetricFilters) (*domain.EmployeeMetricRows, error) {
		check(f)
		return &domain.EmployeeMetricRows{Total: domain.AssignmentMetrics{MaxResponseSeconds: 75, ResponseCount: 2, TotalChats: 4, UnansweredChats: 1}}, nil
	}}, nil)
	got, err := uc.PreviewMetric(ctx, 71, input)
	if err != nil || *got.Total != 3 || got.Unit != "number" || *got.Operands[domain.MetricOverdueShare] != 25 {
		t.Fatalf("formula: %+v, %v", got, err)
	}
	drill := usecase.NewAccountDailyStatsUsecase(&metricChatsRepo{read: func(_ context.Context, _ int64, q domain.MetricChatQuery) ([]domain.MetricChat, error) {
		check(q.Filters)
		return []domain.MetricChat{{ChatID: 37}}, nil
	}}, nil)
	page, err := drill.MetricChats(ctx, 71, input, "", 0)
	if err != nil || len(page.Chats) != 1 || filters.IncludeCurrentChats || filters.IncludeCurrentOverdue || filters.IncludeMaxResponse {
		t.Fatalf("drilldown: %+v, %+v, %v", page, filters, err)
	}
	for _, key := range []domain.MetricKey{domain.MetricTotalChats, domain.MetricOverdueShare} {
		input.Formula.Right.Metric = key
		input.Threshold = &domain.MetricThreshold{Op: domain.MetricGreaterThan, Value: 1}
		if _, err := uc.MetricHistory(ctx, 71, input); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("unexpected history for %s: %v", key, err)
		}
		for _, by := range []string{"day", "week", "none"} {
			query := input
			query.GroupBy, query.ComparePrevious = by, by == "none"
			if _, err := uc.PreviewMetric(ctx, 71, query); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("unexpected %s for %s: %v", by, key, err)
			}
		}
	}
}

func TestPreviewMetric_GroupedFormulaComparison(t *testing.T) {
	ctx := domain.WithAuthClaims(context.Background(), domain.AuthClaims{UserID: 2, CompanyID: 71, Role: domain.RoleOwner})
	day := time.Date(2024, 3, 1, 1, 0, 0, 0, time.FixedZone("east", 3*3600))
	for _, group := range []string{"day", "week", "account", "status", "tag"} {
		t.Run(group, func(t *testing.T) {
			var firstDeadline time.Time
			calls := 0
			repo := &groupedPreviewRepo{read: func(ctx context.Context, id int64, from, to time.Time, by string, filters domain.MetricFilters) (*domain.MetricGroups, error) {
				deadline, ok := ctx.Deadline()
				if !ok || id != 71 || by != group || len(filters.AccountIDs) != 1 || filters.AccountIDs[0] != 17 || filters.IncludeCurrentOverdue ||
					!slices.Equal(filters.Statuses, []string{"negotiation", "new_lead"}) || !slices.Equal(filters.TagIDs, []int64{15, 18}) ||
					!slices.Equal(filters.AlertTypes, []string{"custom", "no_reply"}) {
					t.Fatalf("invalid query: %d %s %+v", id, by, filters)
				}
				calls++
				incoming := 3
				if calls == 1 {
					firstDeadline = deadline
					if from.Format(time.DateOnly) != "2024-03-01" || to.Format(time.DateOnly) != "2024-03-02" {
						t.Fatalf("current: %v %v", from, to)
					}
				} else {
					if deadline != firstDeadline || from.Format(time.DateOnly) != "2024-02-28" || to.Format(time.DateOnly) != "2024-02-29" {
						t.Fatalf("previous: %v %v %v", from, to, deadline)
					}
					incoming = 2
				}
				return &domain.MetricGroups{
					Total:  domain.AssignmentMetrics{MessagesIn: incoming, MessagesOut: 4},
					Groups: []domain.MetricGroup{{Key: "k", Label: "A", Stats: domain.AssignmentMetrics{MessagesIn: incoming}}},
				}, nil
			}}
			uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
			input := usecase.MetricPreviewInput{From: day, To: day.AddDate(0, 0, 1), GroupBy: group, ComparePrevious: true,
				Filters: &domain.MetricFilters{AccountIDs: []int64{17}, Statuses: []string{"negotiation", "new_lead"},
					TagIDs: []int64{15, 18}, AlertTypes: []string{"custom", "no_reply"}},
				Formula: &domain.MetricFormula{Op: domain.MetricSubtract, Left: &domain.MetricFormula{Metric: domain.MetricMessagesIn}, Right: &domain.MetricFormula{Metric: domain.MetricMessagesOut}}}
			got, err := uc.PreviewMetric(ctx, 71, input)
			if err != nil || calls != 2 || got.Comparison == nil || *got.Total != -1 || len(got.Series) != 1 || *got.Series[0].Value != 3 {
				t.Fatalf("current: %+v %v", got, err)
			}
			prev := got.Comparison
			if prev.From != "2024-02-28" || prev.To != "2024-02-29" || *prev.Total != -2 || *prev.Delta != 1 || *prev.Percent != 50 ||
				len(prev.Series) != 1 || prev.Series[0].Key != "k" || *prev.Series[0].Operands[domain.MetricMessagesIn] != 2 {
				t.Fatalf("comparison: %+v", prev)
			}
		})
	}
}

func TestPreviewMetric_ComparisonKeepsOperandsWhenPreviousDivisorIsZero(t *testing.T) {
	ctx := domain.WithAuthClaims(context.Background(), domain.AuthClaims{UserID: 2, CompanyID: 71, Role: domain.RoleOwner})
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	repo := &mockAccountDailyStatsRepo{getDashboardFunc: func(_ context.Context, _ int64, from, _ time.Time) (*domain.DashboardStats, error) {
		if from == day {
			return &domain.DashboardStats{MessagesOut: 8, MessagesIn: 4}, nil
		}
		return &domain.DashboardStats{MessagesOut: 3, MessagesIn: 0}, nil
	}}
	uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
	got, err := uc.PreviewMetric(ctx, 71, usecase.MetricPreviewInput{
		From: day, To: day, ComparePrevious: true,
		Formula: &domain.MetricFormula{Op: domain.MetricDivide,
			Left: &domain.MetricFormula{Metric: domain.MetricMessagesOut}, Right: &domain.MetricFormula{Metric: domain.MetricMessagesIn}},
	})
	if err != nil || got.Total == nil || *got.Total != 2 || got.Comparison == nil {
		t.Fatalf("preview: %+v %v", got, err)
	}
	prev := got.Comparison
	out, in := prev.Operands[domain.MetricMessagesOut], prev.Operands[domain.MetricMessagesIn]
	if prev.Total != nil || prev.Delta != nil || prev.Percent != nil || out == nil || *out != 3 || in == nil || *in != 0 {
		t.Fatalf("previous period: %+v", prev)
	}
}

func TestPreviewMetric_AlertFormulaComparison(t *testing.T) {
	ctx := domain.WithAuthClaims(context.Background(), domain.AuthClaims{UserID: 2, CompanyID: 71, Role: domain.RoleOwner})
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	two := 2.0
	for _, group := range []string{"none", "alert_type"} {
		repo := &groupedPreviewRepo{read: func(ctx context.Context, id int64, from, to time.Time, by string, filters domain.MetricFilters) (*domain.MetricGroups, error) {
			if by != group || from != to {
				t.Fatalf("wrong query %v %v %v", by, from, to)
			}
			rows := &domain.MetricGroups{}
			if from == day {
				rows.Total.AlertsCount = 6
				if group == "alert_type" {
					rows.Groups = []domain.MetricGroup{{Key: "no_reply", Label: "A", Stats: rows.Total}}
				}
			}
			return rows, nil
		}}
		uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
		got, err := uc.PreviewMetric(ctx, 71, usecase.MetricPreviewInput{From: day, To: day, GroupBy: group, ComparePrevious: true,
			Formula: &domain.MetricFormula{Op: domain.MetricDivide, Left: &domain.MetricFormula{Metric: domain.MetricAlertsCount}, Right: &domain.MetricFormula{Value: &two}}})
		if err != nil || *got.Total != 3 || *got.Comparison.Delta != 3 || got.Comparison.Percent != nil || got.Comparison.Series == nil ||
			group == "alert_type" && (len(got.Series) != 1 || *got.Series[0].Value != 3) {
			t.Fatalf("alerts: %+v %v", got, err)
		}
	}
}

func TestPreviewMetric_ComparisonMissingOverflowAndErrors(t *testing.T) {
	ctx := domain.WithAuthClaims(context.Background(), domain.AuthClaims{UserID: 2, CompanyID: 71, Role: domain.RoleOwner})
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		previous  domain.AssignmentMetrics
		count     int
		wantErr   error
		wantDelta bool
	}{
		{name: "missing"},
		{name: "delta overflow", previous: domain.AssignmentMetrics{ResponseCount: 1, AvgResponseSeconds: -math.MaxFloat64}},
		{name: "percent overflow", previous: domain.AssignmentMetrics{ResponseCount: 1, AvgResponseSeconds: 1}, wantDelta: true},
		{name: "previous query error", wantErr: domain.ErrNotFound},
		{name: "too many groups", count: 201, wantErr: domain.ErrValidation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &groupedPreviewRepo{read: func(ctx context.Context, id int64, from, to time.Time, by string, filters domain.MetricFilters) (*domain.MetricGroups, error) {
				if from == day {
					return &domain.MetricGroups{Total: domain.AssignmentMetrics{ResponseCount: 1, AvgResponseSeconds: math.MaxFloat64}}, nil
				}
				if tc.wantErr == domain.ErrNotFound {
					return nil, domain.ErrNotFound
				}
				return &domain.MetricGroups{Total: tc.previous, Groups: make([]domain.MetricGroup, tc.count)}, nil
			}}
			uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
			input := usecase.MetricPreviewInput{From: day, To: day, GroupBy: "account", Metric: domain.MetricAvgResponseTime, ComparePrevious: true}
			if _, err := uc.PreviewMetric(ctx, 72, input); !errors.Is(err, domain.ErrForbidden) {
				t.Fatalf("foreign company: %v", err)
			}
			got, err := uc.PreviewMetric(ctx, 71, input)
			if !errors.Is(err, tc.wantErr) || err != nil && got != nil {
				t.Fatalf("preview: %+v %v", got, err)
			}
			if err == nil && ((got.Comparison.Delta != nil) != tc.wantDelta || got.Comparison.Percent != nil) {
				t.Fatalf("comparison: %+v", got.Comparison)
			}
		})
	}
}

type employeePreviewRepo struct {
	mockAccountDailyStatsRepo
	read func(context.Context, int64, time.Time, time.Time, domain.MetricFilters) (*domain.EmployeeMetricRows, error)
}

func (r *employeePreviewRepo) GetEmployeeMetrics(ctx context.Context, id int64, from, to time.Time, filters domain.MetricFilters) (*domain.EmployeeMetricRows, error) {
	return r.read(ctx, id, from, to, filters)
}

func TestPreviewMetric_EmployeeMessageCountsOnly(t *testing.T) {
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	ctx := domain.WithAuthClaims(context.Background(), domain.AuthClaims{UserID: 2, CompanyID: 71, Role: domain.RoleOwner})
	minSample := 2
	ratio := func(denominator domain.MetricKey) *domain.MetricFormula {
		return &domain.MetricFormula{Op: domain.MetricDivide,
			Left: &domain.MetricFormula{Metric: domain.MetricMessagesOut}, Right: &domain.MetricFormula{Metric: denominator}}
	}
	constant := 5.0
	for _, tc := range []struct {
		name  string
		input usecase.MetricPreviewInput
		want  bool
	}{
		{"total", usecase.MetricPreviewInput{GroupBy: "employee", Metric: domain.MetricTotalMessages}, true},
		{"filtered total", usecase.MetricPreviewInput{Metric: domain.MetricMessagesIn, Filters: &domain.MetricFilters{AccountIDs: []int64{17, 18}}}, true},
		{"single account", usecase.MetricPreviewInput{Metric: domain.MetricMessagesOut, Filters: &domain.MetricFilters{AccountIDs: []int64{17}}}, false},
		{"message ratio", usecase.MetricPreviewInput{GroupBy: "employee", Formula: ratio(domain.MetricMessagesIn),
			Threshold: &domain.MetricThreshold{Op: domain.MetricGreaterThan, MinSample: &minSample}}, true},
		{"mixed ratio", usecase.MetricPreviewInput{GroupBy: "employee", Formula: ratio(domain.MetricActiveChats),
			Filters:   &domain.MetricFilters{EmployeeIDs: []int64{101}, MessageCountsOnly: true},
			Threshold: &domain.MetricThreshold{Op: domain.MetricGreaterThan, MinSample: &minSample, SampleMetric: domain.MetricActiveChats}}, false},
		{"constant", usecase.MetricPreviewInput{GroupBy: "employee", Formula: &domain.MetricFormula{Value: &constant}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			repo := &employeePreviewRepo{read: func(_ context.Context, _ int64, _, _ time.Time, filters domain.MetricFilters) (*domain.EmployeeMetricRows, error) {
				called = true
				if filters.MessageCountsOnly != tc.want {
					t.Fatalf("MessageCountsOnly = %v, want %v", filters.MessageCountsOnly, tc.want)
				}
				return &domain.EmployeeMetricRows{}, nil
			}}
			tc.input.From, tc.input.To = day, day
			if _, err := usecase.NewAccountDailyStatsUsecase(repo, nil).PreviewMetric(ctx, 71, tc.input); err != nil || !called {
				t.Fatalf("employee query called = %v, err = %v", called, err)
			}
		})
	}
}

func TestPreviewMetric_EmployeeSeriesAndAssignmentDetails(t *testing.T) {
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	ctx := domain.WithAuthClaims(context.Background(), domain.AuthClaims{UserID: 2, CompanyID: 71, Role: domain.RoleOwner})
	rows := &domain.EmployeeMetricRows{
		Total: domain.AssignmentMetrics{MessagesIn: 4, MessagesOut: 3, ResponseCount: 3, AvgResponseSeconds: 10},
		Employees: []domain.AssignmentMetrics{
			{EmployeeID: 101, EmployeeName: "First", MessagesIn: 4, MessagesOut: 1, ResponseCount: 1},
			{EmployeeID: 102, EmployeeName: "Second", MessagesOut: 2, ResponseCount: 2, AvgResponseSeconds: 15},
			{EmployeeID: 103, EmployeeName: "Third"},
		},
		Assignments: []domain.AssignmentMetrics{{AccountID: 17, EmployeeID: 101}},
	}
	repo := &employeePreviewRepo{read: func(ctx context.Context, id int64, from, to time.Time, filters domain.MetricFilters) (*domain.EmployeeMetricRows, error) {
		if _, ok := ctx.Deadline(); !ok || id != 71 || from != day || to != day || len(filters.AccountIDs) != 1 || filters.AccountIDs[0] != 17 || filters.MessageCountsOnly {
			t.Fatalf("unexpected employee query: %d %v %v %+v", id, from, to, filters)
		}
		return rows, nil
	}}
	uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
	input := usecase.MetricPreviewInput{
		From: day, To: day, GroupBy: "employee", Filters: &domain.MetricFilters{AccountIDs: []int64{17}},
		Formula: &domain.MetricFormula{Op: domain.MetricDivide,
			Left: &domain.MetricFormula{Metric: domain.MetricMessagesOut}, Right: &domain.MetricFormula{Metric: domain.MetricMessagesIn}},
		Threshold: &domain.MetricThreshold{Op: domain.MetricGreaterThan, Value: 0.5},
	}
	got, err := uc.PreviewMetric(ctx, 71, input)
	if err != nil || got.Total == nil || *got.Total != 0.75 || got.ThresholdTriggered == nil || !*got.ThresholdTriggered ||
		len(got.Series) != 3 || got.Series[0].Key != "101" || got.Series[0].Label != "First" ||
		got.Series[0].Value == nil || *got.Series[0].Value != 0.25 || got.Series[1].Value != nil ||
		len(got.Assignments) != 1 || got.Assignments[0].EmployeeID != 101 {
		t.Fatalf("employee ratio: %+v, %v", got, err)
	}
	if len(got.Operands) != 2 || got.Operands[domain.MetricMessagesIn] == nil || *got.Operands[domain.MetricMessagesIn] != 4 ||
		len(got.Series[1].Operands) != 2 || got.Series[1].Operands[domain.MetricMessagesIn] == nil || *got.Series[1].Operands[domain.MetricMessagesIn] != 0 {
		t.Fatalf("unexpected operands: %+v", got)
	}
	input.Metric, input.Formula = domain.MetricAvgResponseTime, nil
	got, err = uc.PreviewMetric(ctx, 71, input)
	if err != nil || got.Unit != "seconds" || got.Total == nil || *got.Total != 10 || len(got.Series) != 3 ||
		got.Series[0].Value == nil || *got.Series[0].Value != 0 || got.Series[2].Value != nil {
		t.Fatalf("weighted average, instant reply and missing average: %+v, %v", got, err)
	}
	input.GroupBy = "none"
	rows.Total = domain.AssignmentMetrics{}
	input.Threshold.Op = domain.MetricLessThan
	got, err = uc.PreviewMetric(ctx, 71, input)
	if err != nil || got.Total != nil || got.ThresholdTriggered == nil || *got.ThresholdTriggered ||
		got.Series == nil || len(got.Series) != 0 || len(got.Assignments) != 0 {
		t.Fatalf("empty filtered total: %+v, %v", got, err)
	}
}

func TestPreviewMetric_ResponseMeasurementAndOperands(t *testing.T) {
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, count := range []int{0, 1} {
		repo := &mockAccountDailyStatsRepo{getDashboardFunc: func(context.Context, int64, time.Time, time.Time) (*domain.DashboardStats, error) {
			return &domain.DashboardStats{ResponseCount: count}, nil
		}}
		uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
		input := usecase.MetricPreviewInput{From: day, To: day, Metric: domain.MetricAvgResponseTime,
			Threshold: &domain.MetricThreshold{Op: domain.MetricLessThan, Value: 1}}
		for _, formula := range []bool{false, true} {
			if formula {
				two := 2.0
				input.Metric = ""
				input.Formula = &domain.MetricFormula{Op: domain.MetricMultiply,
					Left: &domain.MetricFormula{Metric: domain.MetricAvgResponseTime}, Right: &domain.MetricFormula{Value: &two}}
			}
			got, err := uc.PreviewMetric(context.Background(), 71, input)
			if err != nil || got.ThresholdTriggered == nil || *got.ThresholdTriggered != (count > 0) ||
				(got.Total == nil) != (count == 0) || (got.Total != nil && *got.Total != 0) {
				t.Fatalf("count %d formula %v: %+v, %v", count, formula, got, err)
			}
			value, ok := got.Operands[domain.MetricAvgResponseTime]
			if !formula && got.Operands != nil || formula && (len(got.Operands) != 1 || !ok || (value == nil) != (count == 0) || value != nil && *value != 0) {
				t.Fatalf("unexpected operands: %+v", got.Operands)
			}
		}
	}
}

func TestPreviewMetric_OnlyQueriesCurrentOverdueWhenReferenced(t *testing.T) {
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	ctx := domain.WithAuthClaims(context.Background(), domain.AuthClaims{UserID: 2, CompanyID: 71, Role: domain.RoleOwner})
	for _, tt := range []struct {
		name    string
		metric  domain.MetricKey
		formula *domain.MetricFormula
		want    bool
	}{
		{name: "historical", metric: domain.MetricMessagesIn},
		{name: "current", metric: domain.MetricUnansweredChats, want: true},
		{name: "nested current", want: true, formula: &domain.MetricFormula{
			Op: domain.MetricAdd, Left: &domain.MetricFormula{Metric: domain.MetricMessagesIn},
			Right: &domain.MetricFormula{Op: domain.MetricSubtract,
				Left:  &domain.MetricFormula{Metric: domain.MetricUnansweredChats},
				Right: &domain.MetricFormula{Metric: domain.MetricMessagesOut}},
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := &employeePreviewRepo{read: func(_ context.Context, _ int64, _, _ time.Time, filters domain.MetricFilters) (*domain.EmployeeMetricRows, error) {
				if filters.IncludeCurrentOverdue != tt.want {
					t.Fatalf("IncludeCurrentOverdue = %v, want %v", filters.IncludeCurrentOverdue, tt.want)
				}
				return &domain.EmployeeMetricRows{}, nil
			}}
			uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
			filters := &domain.MetricFilters{AccountIDs: []int64{17}, IncludeCurrentOverdue: !tt.want}
			_, err := uc.PreviewMetric(ctx, 71, usecase.MetricPreviewInput{
				From: day, To: day, GroupBy: "employee", Metric: tt.metric, Formula: tt.formula, Filters: filters,
			})
			if err != nil || filters.IncludeCurrentOverdue == tt.want {
				t.Fatalf("query failed or modified input filters: %+v, %v", filters, err)
			}
		})
	}
}

func TestPreviewMetric_EmployeeValidationAndAccess(t *testing.T) {
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	input := usecase.MetricPreviewInput{From: day, To: day, GroupBy: "employee", Metric: domain.MetricTotalMessages}
	calls := 0
	repo := &employeePreviewRepo{read: func(context.Context, int64, time.Time, time.Time, domain.MetricFilters) (*domain.EmployeeMetricRows, error) {
		calls++
		return nil, domain.ErrNotFound
	}}
	uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
	for _, claims := range []domain.AuthClaims{
		{UserID: 2, CompanyID: 71, Role: domain.RoleManager},
		{UserID: 3, CompanyID: 72, Role: domain.RoleOwner},
	} {
		ctx := domain.WithAuthClaims(context.Background(), claims)
		if _, err := uc.PreviewMetric(ctx, 71, input); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("unexpected scope error: %v", err)
		}
	}
	ctx := domain.WithAuthClaims(context.Background(), domain.AuthClaims{UserID: 2, CompanyID: 71, Role: domain.RoleOwner})
	for _, filter := range []domain.MetricFilters{
		{}, {EmployeeIDs: []int64{}}, {AccountIDs: []int64{-2}}, {EmployeeIDs: []int64{1, 1}},
		{EmployeeIDs: []int64{3}, AccountIDs: []int64{}}, {AccountIDs: make([]int64, 201)},
		{Statuses: []string{}}, {Statuses: []string{"invalid"}}, {Statuses: []string{"lost", "lost"}},
		{TagIDs: []int64{}}, {TagIDs: []int64{0}}, {TagIDs: []int64{1, 1}}, {TagIDs: make([]int64, 201)},
		{AlertTypes: []string{}}, {AlertTypes: []string{"custom", "personal_chat"}}, {AlertTypes: []string{"urgent", "urgent"}},
		{EmployeeIDs: []int64{2}, AlertTypes: []string{"unknown"}}, {TagIDs: []int64{1}, Statuses: []string{""}},
	} {
		input.Filters = &filter
		if _, err := uc.PreviewMetric(ctx, 71, input); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("expected validation error for %+v, got %v", filter, err)
		}
	}
	for i, filter := range []domain.MetricFilters{
		{EmployeeIDs: []int64{3}}, {TagIDs: []int64{8}}, {Statuses: []string{"lost"}}, {AlertTypes: []string{"custom"}},
	} {
		input.Filters = &filter
		if _, err := uc.PreviewMetric(ctx, 71, input); !errors.Is(err, domain.ErrNotFound) || calls != i+1 {
			t.Fatalf("filter %+v: unexpected error %v or calls %d", filter, err, calls)
		}
	}
}

func TestPreviewMetric_ReadsDashboardForCompanyAndCalendarPeriod(t *testing.T) {
	const companyID int64 = 71
	ctx := domain.WithAuthClaims(context.Background(), domain.AuthClaims{
		UserID: 12, CompanyID: companyID, Role: domain.RoleOwner,
	})
	from := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2024, 12, 31, 0, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		metric domain.MetricKey
		total  float64
		unit   string
	}{
		{domain.MetricMessagesIn, 20, "count"},
		{domain.MetricMessagesOut, 30, "count"},
		{domain.MetricTotalMessages, 50, "count"},
		{domain.MetricActiveChats, 7, "count"},
		{domain.MetricNewContacts, 4, "count"},
		{domain.MetricAvgResponseTime, 1.5, "seconds"},
		{domain.MetricUnansweredChats, 3, "count"},
	} {
		t.Run(string(tt.metric), func(t *testing.T) {
			calls := 0
			repo := &mockAccountDailyStatsRepo{getDashboardFunc: func(_ context.Context, gotCompany int64, gotFrom, gotTo time.Time) (*domain.DashboardStats, error) {
				calls++
				if gotCompany != companyID || !gotFrom.Equal(from) || !gotTo.Equal(to) {
					t.Fatalf("unexpected dashboard query: company %d, dates %v through %v", gotCompany, gotFrom, gotTo)
				}
				return &domain.DashboardStats{
					MessagesIn: 20, MessagesOut: 30, ActiveChats: 7, NewContacts: 4,
					AvgResponseTime: 1500 * time.Millisecond, UnansweredChats: 3,
				}, nil
			}}
			uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
			local := time.FixedZone("west", -8*60*60)
			preview, err := uc.PreviewMetric(ctx, companyID, usecase.MetricPreviewInput{
				From: from, To: time.Date(2024, 12, 31, 20, 0, 0, 0, local), GroupBy: "none", Metric: tt.metric,
			})
			if err != nil {
				t.Fatal(err)
			}
			if calls != 1 || preview.Metric != tt.metric || preview.Unit != tt.unit || preview.Total == nil || *preview.Total != tt.total {
				t.Fatalf("got %d queries and preview %+v, want one query and %v %s", calls, preview, tt.total, tt.unit)
			}
			if preview.Series == nil || len(preview.Series) != 0 || preview.ThresholdTriggered != nil {
				t.Fatalf("unexpected series or threshold in %+v", preview)
			}
		})
	}
}

func TestPreviewMetric_FormulaAndThreshold(t *testing.T) {
	from := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name      string
		incoming  int
		threshold domain.MetricThreshold
		total     float64
		absent    bool
		triggered bool
	}{
		{name: "equal inclusive threshold", incoming: 10, threshold: domain.MetricThreshold{Op: domain.MetricGreaterOrEqual, Value: 2}, total: 2, triggered: true},
		{name: "equal exclusive threshold", incoming: 10, threshold: domain.MetricThreshold{Op: domain.MetricGreaterThan, Value: 2}, total: 2},
		{name: "division by zero", threshold: domain.MetricThreshold{Op: domain.MetricLessOrEqual, Value: 2}, absent: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := &mockAccountDailyStatsRepo{getDashboardFunc: func(context.Context, int64, time.Time, time.Time) (*domain.DashboardStats, error) {
				return &domain.DashboardStats{MessagesIn: tt.incoming, MessagesOut: 20}, nil
			}}
			uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
			preview, err := uc.PreviewMetric(context.Background(), 71, usecase.MetricPreviewInput{
				From: from, To: from,
				Formula: &domain.MetricFormula{
					Op: domain.MetricDivide, Left: &domain.MetricFormula{Metric: domain.MetricMessagesOut}, Right: &domain.MetricFormula{Metric: domain.MetricMessagesIn},
				},
				Threshold: &tt.threshold,
			})
			if err != nil {
				t.Fatal(err)
			}
			if preview.Metric != "" || preview.Unit != "number" {
				t.Fatalf("unexpected formula preview metadata: %+v", preview)
			}
			if tt.absent && preview.Total != nil || !tt.absent && (preview.Total == nil || *preview.Total != tt.total) {
				t.Fatalf("unexpected threshold input: total %v, want %v (absent %v)", preview.Total, tt.total, tt.absent)
			}
			if preview.ThresholdTriggered == nil || *preview.ThresholdTriggered != tt.triggered {
				t.Fatalf("unexpected threshold outcome: %v, want %v", preview.ThresholdTriggered, tt.triggered)
			}
		})
	}
}

func TestPreviewMetric_RejectsInvalidAndUnauthorizedRequestsBeforeLoad(t *testing.T) {
	const companyID int64 = 71
	employeeID := int64(12)
	baseDate := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	valid := usecase.MetricPreviewInput{From: baseDate, To: baseDate, Metric: domain.MetricMessagesIn}
	for _, tt := range []struct {
		name      string
		claims    *domain.AuthClaims
		companyID int64
		change    func(*usecase.MetricPreviewInput)
		want      error
	}{
		{name: "invalid company", want: domain.ErrValidation},
		{name: "missing from", companyID: companyID, change: func(i *usecase.MetricPreviewInput) { i.From = time.Time{} }, want: domain.ErrValidation},
		{name: "missing to", companyID: companyID, change: func(i *usecase.MetricPreviewInput) { i.To = time.Time{} }, want: domain.ErrValidation},
		{name: "year zero", companyID: companyID, change: func(i *usecase.MetricPreviewInput) {
			i.From = time.Date(0, 12, 31, 0, 0, 0, 0, time.UTC)
			i.To = time.Date(1, 1, 2, 0, 0, 0, 0, time.UTC)
		}, want: domain.ErrValidation},
		{name: "five-digit year", companyID: companyID, change: func(i *usecase.MetricPreviewInput) {
			i.From = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
			i.To = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
		}, want: domain.ErrValidation},
		{name: "reversed dates", companyID: companyID, change: func(i *usecase.MetricPreviewInput) { i.To = baseDate.AddDate(0, 0, -1) }, want: domain.ErrValidation},
		{name: "367 calendar days", companyID: companyID, change: func(i *usecase.MetricPreviewInput) { i.To = baseDate.AddDate(0, 0, 366) }, want: domain.ErrValidation},
		{name: "unsupported grouping", companyID: companyID, change: func(i *usecase.MetricPreviewInput) { i.GroupBy = "hour" }, want: domain.ErrValidation},
		{name: "unknown metric", companyID: companyID, change: func(i *usecase.MetricPreviewInput) { i.Metric = "unknown" }, want: domain.ErrValidation},
		{name: "201 daily groups", companyID: companyID, change: func(i *usecase.MetricPreviewInput) {
			i.GroupBy, i.To = "day", baseDate.AddDate(0, 0, 200)
		}, want: domain.ErrValidation},
		{name: "previous year zero", companyID: companyID, change: func(i *usecase.MetricPreviewInput) {
			i.From = time.Date(1, 1, 2, 0, 0, 0, 0, time.UTC)
			i.To, i.ComparePrevious = i.From.AddDate(0, 0, 1), true
		}, want: domain.ErrValidation},
		{name: "alerts by employee", companyID: companyID, change: func(i *usecase.MetricPreviewInput) {
			i.GroupBy, i.Metric = "employee", domain.MetricAlertsCount
		}, want: domain.ErrValidation},
		{name: "messages by alert type", companyID: companyID, change: func(i *usecase.MetricPreviewInput) {
			i.GroupBy = "alert_type"
		}, want: domain.ErrValidation},
		{name: "mixed alerts formula", companyID: companyID, change: func(i *usecase.MetricPreviewInput) {
			i.Metric = ""
			i.Formula = &domain.MetricFormula{Op: domain.MetricAdd,
				Left: &domain.MetricFormula{Metric: domain.MetricAlertsCount}, Right: &domain.MetricFormula{Metric: domain.MetricMessagesIn}}
		}, want: domain.ErrValidation},
		{name: "daily snapshot", companyID: companyID, change: func(i *usecase.MetricPreviewInput) {
			i.GroupBy, i.Metric = "day", domain.MetricUnansweredChats
		}, want: domain.ErrValidation},
		{name: "weekly snapshot as formula", companyID: companyID, change: func(i *usecase.MetricPreviewInput) {
			i.GroupBy, i.Metric = "week", ""
			i.Formula = &domain.MetricFormula{Metric: domain.MetricUnansweredChats}
		}, want: domain.ErrValidation},
		{name: "snapshot comparison as formula", companyID: companyID, change: func(i *usecase.MetricPreviewInput) {
			i.ComparePrevious, i.Metric = true, ""
			i.Formula = &domain.MetricFormula{Op: domain.MetricAdd,
				Left: &domain.MetricFormula{Metric: domain.MetricMessagesIn}, Right: &domain.MetricFormula{Metric: domain.MetricUnansweredChats}}
		}, want: domain.ErrValidation},
		{name: "missing metric and formula", companyID: companyID, change: func(i *usecase.MetricPreviewInput) { i.Metric = "" }, want: domain.ErrValidation},
		{name: "metric and formula together", companyID: companyID, change: func(i *usecase.MetricPreviewInput) {
			i.Formula = &domain.MetricFormula{Metric: domain.MetricMessagesIn}
		}, want: domain.ErrValidation},
		{name: "incomplete formula", companyID: companyID, change: func(i *usecase.MetricPreviewInput) {
			i.Metric = ""
			i.Formula = &domain.MetricFormula{Op: domain.MetricDivide}
		}, want: domain.ErrValidation},
		{name: "unknown comparison", companyID: companyID, change: func(i *usecase.MetricPreviewInput) { i.Threshold = &domain.MetricThreshold{Op: "eq", Value: 1} }, want: domain.ErrValidation},
		{name: "foreign company owner", companyID: companyID, claims: &domain.AuthClaims{UserID: 4, CompanyID: 72, Role: domain.RoleOwner}, want: domain.ErrForbidden},
		{name: "same company manager", companyID: companyID, claims: &domain.AuthClaims{UserID: 5, CompanyID: companyID, Role: domain.RoleManager, EmployeeID: &employeeID}, want: domain.ErrForbidden},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			if tt.claims != nil {
				ctx = domain.WithAuthClaims(ctx, *tt.claims)
			}
			input := valid
			if tt.change != nil {
				tt.change(&input)
			}
			repo := &mockAccountDailyStatsRepo{getDashboardFunc: func(context.Context, int64, time.Time, time.Time) (*domain.DashboardStats, error) {
				t.Fatal("unexpected dashboard query")
				return nil, nil
			}}
			uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
			if preview, err := uc.PreviewMetric(ctx, tt.companyID, input); preview != nil || !errors.Is(err, tt.want) {
				t.Fatalf("got preview %+v and error %v, want %v", preview, err, tt.want)
			}
		})
	}
}

func TestPreviewMetric_BoundsDashboardQueryDeadline(t *testing.T) {
	day := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	input := usecase.MetricPreviewInput{From: day, To: day, Metric: domain.MetricMessagesIn}
	for _, tt := range []struct {
		name          string
		parentTimeout time.Duration
	}{
		{name: "preview deadline"},
		{name: "earlier inherited deadline", parentTimeout: time.Second},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			var inheritedDeadline time.Time
			if tt.parentTimeout != 0 {
				inheritedDeadline = time.Now().Add(tt.parentTimeout)
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, inheritedDeadline)
				defer cancel()
			}
			started := time.Now()
			repo := &mockAccountDailyStatsRepo{getDashboardFunc: func(ctx context.Context, _ int64, _, _ time.Time) (*domain.DashboardStats, error) {
				deadline, ok := ctx.Deadline()
				if !ok {
					t.Fatal("dashboard query has no deadline")
				}
				if !inheritedDeadline.IsZero() {
					if !deadline.Equal(inheritedDeadline) {
						t.Fatalf("got deadline %v, want inherited %v", deadline, inheritedDeadline)
					}
				} else if deadline.Before(started.Add(10*time.Second)) || deadline.After(time.Now().Add(10*time.Second)) {
					t.Fatalf("got deadline %v, want 10 seconds from query start", deadline)
				}
				return &domain.DashboardStats{}, nil
			}}
			uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
			if _, err := uc.PreviewMetric(ctx, 71, input); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPreviewMetric_PreservesDashboardErrorAndRejectsNilStats(t *testing.T) {
	day := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	input := usecase.MetricPreviewInput{From: day, To: day, Metric: domain.MetricMessagesIn}
	repo := &mockAccountDailyStatsRepo{getDashboardFunc: func(context.Context, int64, time.Time, time.Time) (*domain.DashboardStats, error) {
		return nil, domain.ErrNotFound
	}}
	uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
	if preview, err := uc.PreviewMetric(context.Background(), 71, input); preview != nil || !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("got preview %+v and error %v, want dashboard error", preview, err)
	}
	repo.getDashboardFunc = func(context.Context, int64, time.Time, time.Time) (*domain.DashboardStats, error) {
		return nil, nil
	}
	if preview, err := uc.PreviewMetric(context.Background(), 71, input); preview != nil || err == nil {
		t.Fatalf("got preview %+v and error %v, want error for nil dashboard result", preview, err)
	}
}
