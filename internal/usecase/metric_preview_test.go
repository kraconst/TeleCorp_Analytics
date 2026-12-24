package usecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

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
		{name: "unsupported grouping", companyID: companyID, change: func(i *usecase.MetricPreviewInput) { i.GroupBy = "day" }, want: domain.ErrValidation},
		{name: "unknown metric", companyID: companyID, change: func(i *usecase.MetricPreviewInput) { i.Metric = "alerts_count" }, want: domain.ErrValidation},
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
