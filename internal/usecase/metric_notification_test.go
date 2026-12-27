package usecase_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type notificationRepo struct {
	groupedPreviewRepo
	watches   []domain.MetricWatch
	cursors   []int64
	records   []*domain.MetricNotification
	checkedAt time.Time
	reader    [3]int64
}

func (r *notificationRepo) ListMetricWatches(_ context.Context, afterID int64, limit int) ([]domain.MetricWatch, error) {
	r.cursors = append(r.cursors, afterID)
	return r.watches[afterID:min(afterID+int64(limit), int64(len(r.watches)))], nil
}

func (r *notificationRepo) RecordMetricCheck(_ context.Context, w domain.MetricWatch, checkedAt time.Time, n *domain.MetricNotification) (bool, error) {
	r.checkedAt = checkedAt
	r.records = append(r.records, n)
	return n != nil, nil
}

func (r *notificationRepo) ListMetricNotifications(_ context.Context, companyID, userID, beforeID int64, limit int) (*domain.MetricNotificationPage, error) {
	r.reader = [3]int64{companyID, userID, beforeID}
	return &domain.MetricNotificationPage{}, nil
}

func (r *notificationRepo) MarkMetricNotificationsRead(_ context.Context, companyID, userID, throughID int64) error {
	r.reader = [3]int64{companyID, userID, throughID}
	return nil
}

func TestMetricNotificationsScan(t *testing.T) {
	r := &notificationRepo{}
	minSample := 2
	// First page includes opted-out widgets. Only explicit watches may be evaluated.
	for id := int64(1); id <= 102; id++ {
		q := domain.MetricWidgetQuery{
			From: "2020-01-01", To: "2020-02-01", ComparePrevious: true, GroupBy: "account",
			Metric: domain.MetricMessagesIn, Filters: &domain.MetricFilters{AccountIDs: []int64{8}},
			Threshold: &domain.MetricThreshold{Notify: id >= 98, Op: domain.MetricGreaterThan, Value: 3, MinSample: &minSample},
		}
		if id == 99 {
			q.Metric = domain.MetricAvgResponseTime
		}
		r.watches = append(r.watches, domain.MetricWatch{Timezone: "Pacific/Kiritimati", Widget: domain.MetricWidget{
			ID: id, CompanyID: id + 100, Title: "Incoming", Query: q,
		}})
	}
	var dates []time.Time
	readErr := errors.New("failed read")
	r.read = func(ctx context.Context, companyID int64, from, to time.Time, group string, filters domain.MetricFilters) (*domain.MetricGroups, error) {
		if _, ok := ctx.Deadline(); !ok || !from.Equal(to) || group != "account" || !slices.Equal(filters.AccountIDs, []int64{8}) {
			t.Fatalf("invalid preview: %s %s %s %+v", from, to, group, filters)
		}
		dates = append(dates, from)
		if companyID == 198 {
			return nil, readErr
		}
		return &domain.MetricGroups{Total: domain.AssignmentMetrics{MessagesIn: map[int64]int{200: 1, 201: 3, 202: 4}[companyID]}}, nil
	}
	uc := usecase.NewAccountDailyStatsUsecase(r, nil)
	count, err := uc.CheckMetricNotifications(context.Background())
	if count != 1 || !errors.Is(err, readErr) || len(dates) != 5 || !slices.Equal(r.cursors, []int64{0, 100}) {
		t.Fatalf("scan: %d %v dates=%v cursors=%v", count, err, dates, r.cursors)
	}
	if len(r.records) != 2 || r.records[0] != nil || r.records[1] == nil {
		t.Fatalf("unexpected transitions %+v", r.records)
	}
	n := r.records[1]
	day := r.checkedAt.In(time.FixedZone("UTC+14", 14*3600)).Format(time.DateOnly)
	if n.WidgetID != 102 || n.Title != "Incoming" || n.Value != 4 || n.Threshold != 3 || n.SampleSize == nil || *n.SampleSize != 4 || n.Day != day || dates[4].Format(time.DateOnly) != day {
		t.Fatalf("unexpected snapshot %+v", n)
	}
}

func TestMetricNotificationPermissions(t *testing.T) {
	r := &notificationRepo{}
	uc := usecase.NewAccountDailyStatsUsecase(r, nil)
	employee := int64(5)
	for _, claims := range []domain.AuthClaims{
		{Role: domain.RoleOwner, CompanyID: 2, UserID: 8},
		{Role: domain.RoleManager, CompanyID: 1, UserID: 8, EmployeeID: &employee},
		{Role: domain.RoleOwner, CompanyID: 1},
	} {
		ctx := domain.WithAuthClaims(context.Background(), claims)
		if _, err := uc.CheckMetricNotifications(ctx); !errors.Is(err, domain.ErrForbidden) {
			t.Fatal(err)
		}
		if _, err := uc.ListMetricNotifications(ctx, 1, 0); !errors.Is(err, domain.ErrForbidden) {
			t.Fatal(err)
		}
		if err := uc.MarkMetricNotificationsRead(ctx, 1, 4); !errors.Is(err, domain.ErrForbidden) {
			t.Fatal(err)
		}
	}
	ctx := domain.WithAuthClaims(context.Background(), domain.AuthClaims{Role: domain.RoleOwner, CompanyID: 1, UserID: 8})
	if _, err := uc.ListMetricNotifications(ctx, 1, 5); err != nil || r.reader != [3]int64{1, 8, 5} {
		t.Fatal(err, r.reader)
	}
	if err := uc.MarkMetricNotificationsRead(ctx, 1, 6); err != nil || r.reader != [3]int64{1, 8, 6} {
		t.Fatal(err, r.reader)
	}
	if err := uc.MarkMetricNotificationsRead(ctx, 1, 0); !errors.Is(err, domain.ErrValidation) {
		t.Fatal(err)
	}
	if _, err := uc.ListMetricNotifications(context.Background(), 1, 0); err != nil || r.reader != [3]int64{1, 0, 0} {
		t.Fatal(err, r.reader)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := uc.CheckMetricNotifications(cancelled); !errors.Is(err, context.Canceled) || len(r.cursors) != 0 {
		t.Fatal(err, r.cursors)
	}
}
