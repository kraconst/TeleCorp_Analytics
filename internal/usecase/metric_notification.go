package usecase

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

func (u *AccountDailyStatsUsecase) notificationRepo() (MetricNotificationRepository, error) {
	repo, ok := u.repo.(MetricNotificationRepository)
	if !ok || isNilDependency(repo) {
		return nil, errors.New("metric notification repository is not configured")
	}
	return repo, nil
}

// CheckMetricNotifications is a system-only scan. Its count covers new incidents
// even when other widgets fail or the scan is interrupted.
func (u *AccountDailyStatsUsecase) CheckMetricNotifications(ctx context.Context) (int, error) {
	if _, ok := domain.AuthClaimsFrom(ctx); ok {
		return 0, domain.ErrForbidden
	}
	repo, err := u.notificationRepo()
	if err != nil {
		return 0, err
	}
	select {
	case u.notificationScan <- struct{}{}:
		defer func() { <-u.notificationScan }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	const batchSize = 100
	start := u.notificationAfterID
	afterID, wrapped := start, false
	var created, failed int
	var firstErr error
	finish := func(err error) (int, error) {
		if failed > 0 {
			err = errors.Join(err, fmt.Errorf("%d metric checks failed, first: %w", failed, firstErr))
		}
		return created, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return finish(err)
		}
		pageCtx, cancel := context.WithTimeout(ctx, metricPreviewTimeout)
		watches, err := repo.ListMetricWatches(pageCtx, afterID, batchSize)
		cancel()
		if err != nil {
			return finish(err)
		}
		for _, watch := range watches {
			if err := ctx.Err(); err != nil {
				return finish(err)
			}
			if watch.Widget.ID <= afterID {
				return finish(errors.New("metric watch cursor did not advance"))
			}
			if wrapped && watch.Widget.ID > start {
				u.notificationAfterID = 0
				return finish(nil)
			}
			// Advance even on timeout so a slow widget cannot starve the tail.
			afterID = watch.Widget.ID
			u.notificationAfterID = afterID
			inserted, err := u.checkMetricWatch(ctx, repo, watch)
			if err != nil {
				failed++
				if firstErr == nil {
					firstErr = fmt.Errorf("widget %d: %w", afterID, err)
				}
			} else if inserted {
				created++
			}
		}
		if err := ctx.Err(); err != nil {
			return finish(err)
		}
		if wrapped && afterID == start {
			u.notificationAfterID = 0
			return finish(nil)
		}
		if len(watches) < batchSize {
			if start == 0 || wrapped {
				u.notificationAfterID = 0
				return finish(nil)
			}
			afterID, wrapped = 0, true
		}
	}
}

func (u *AccountDailyStatsUsecase) checkMetricWatch(ctx context.Context, repo MetricNotificationRepository, watch domain.MetricWatch) (bool, error) {
	q := watch.Widget.Query
	if q.Threshold == nil || !q.Threshold.Notify {
		return false, nil
	}
	loc, err := time.LoadLocation(watch.Timezone)
	if err != nil {
		return false, err
	}
	checkedAt := time.Now().UTC()
	today := asMetricDate(checkedAt.In(loc))
	result, err := u.PreviewMetric(ctx, watch.Widget.CompanyID, MetricPreviewInput{
		From: today, To: today, GroupBy: q.GroupBy, Filters: q.Filters,
		Metric: q.Metric, Formula: q.Formula, Threshold: q.Threshold,
	})
	if err != nil {
		return false, err
	}
	// Missing data cannot establish that an existing breach has ended.
	if result == nil || result.Total == nil || result.InsufficientSample || result.ThresholdTriggered == nil {
		return false, nil
	}
	var n *domain.MetricNotification
	if *result.ThresholdTriggered {
		n = &domain.MetricNotification{
			WidgetID: watch.Widget.ID, Title: watch.Widget.Title, Day: today.Format(time.DateOnly),
			Unit: result.Unit, Op: q.Threshold.Op, Threshold: q.Threshold.Value,
			Value: *result.Total, SampleSize: result.SampleSize,
		}
	}
	writeCtx, cancel := context.WithTimeout(ctx, metricPreviewTimeout)
	defer cancel()
	return repo.RecordMetricCheck(writeCtx, watch, checkedAt, n)
}

func (u *AccountDailyStatsUsecase) notificationOwner(ctx context.Context, companyID int64) (MetricNotificationRepository, int64, error) {
	if companyID <= 0 {
		return nil, 0, fmt.Errorf("%w: company_id must be positive", domain.ErrValidation)
	}
	if err := u.requireCompanyOwner(ctx, companyID); err != nil {
		return nil, 0, err
	}
	claims, authenticated := domain.AuthClaimsFrom(ctx)
	if authenticated && claims.UserID <= 0 {
		return nil, 0, domain.ErrForbidden
	}
	repo, err := u.notificationRepo()
	return repo, claims.UserID, err
}

func (u *AccountDailyStatsUsecase) ListMetricNotifications(ctx context.Context, companyID, beforeID int64) (*domain.MetricNotificationPage, error) {
	repo, userID, err := u.notificationOwner(ctx, companyID)
	if err != nil {
		return nil, err
	}
	if beforeID < 0 {
		return nil, fmt.Errorf("%w: before_id cannot be negative", domain.ErrValidation)
	}
	ctx, cancel := context.WithTimeout(ctx, metricPreviewTimeout)
	defer cancel()
	return repo.ListMetricNotifications(ctx, companyID, userID, beforeID, 20)
}

func (u *AccountDailyStatsUsecase) MarkMetricNotificationsRead(ctx context.Context, companyID, throughID int64) error {
	repo, userID, err := u.notificationOwner(ctx, companyID)
	if err != nil {
		return err
	}
	if throughID <= 0 {
		return fmt.Errorf("%w: through_id must be positive", domain.ErrValidation)
	}
	ctx, cancel := context.WithTimeout(ctx, metricPreviewTimeout)
	defer cancel()
	return repo.MarkMetricNotificationsRead(ctx, companyID, userID, throughID)
}
