package usecase

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

func (input *MetricPreviewInput) validateThreshold(keys map[domain.MetricKey]*float64) error {
	// Resolve defaults on a private copy, never mutate a saved widget.
	t := *input.Threshold
	if err := t.Validate(); err != nil || t.MinSample == nil {
		return err
	}
	if t.SampleMetric == "" {
		if f := input.Formula; f != nil && f.Op == domain.MetricDivide && f.Right.Metric != "" {
			t.SampleMetric = f.Right.Metric
		} else if len(keys) == 1 {
			for k := range keys {
				t.SampleMetric = k
			}
		}
	}
	if _, ok := keys[t.SampleMetric]; !ok {
		return fmt.Errorf("%w: sample_metric must identify a metric in this query", domain.ErrValidation)
	}
	input.Threshold = &t
	return nil
}

// MetricHistory evaluates one total per local calendar day, without sending alerts.
func (u *AccountDailyStatsUsecase) MetricHistory(ctx context.Context, companyID int64, input MetricPreviewInput) (*domain.MetricThresholdHistory, error) {
	if companyID <= 0 || input.Threshold == nil {
		return nil, fmt.Errorf("%w: positive company_id and threshold required", domain.ErrValidation)
	}
	input.ComparePrevious = false
	if err := input.validateQuery(true); err != nil {
		return nil, err
	}
	if err := u.requireCompanyOwner(ctx, companyID); err != nil {
		return nil, err
	}
	repo, ok := u.repo.(MetricHistoryRepository)
	if !ok {
		return nil, errors.New("metric history repository is not configured")
	}
	var filters domain.MetricFilters
	if input.Filters != nil {
		filters = *input.Filters
	}
	_, alerts := input.metricKeys()[domain.MetricAlertsCount]
	queryCtx, cancel := context.WithTimeout(ctx, metricPreviewTimeout)
	defer cancel()
	rows, err := repo.GetMetricHistory(queryCtx, companyID, input.From, input.To, input.GroupBy, filters, alerts)
	if err != nil {
		return nil, fmt.Errorf("metric history: %w", err)
	}
	result := &domain.MetricThresholdHistory{}
	for day := input.From; !day.After(input.To); day = day.AddDate(0, 0, 1) {
		key := day.Format(time.DateOnly)
		// Zero counts are measured even on empty days, unlike averages and 0/0.
		preview, err := input.preview(rows[key])
		if err != nil {
			return nil, fmt.Errorf("metric history on %s: %w", key, err)
		}
		point := domain.MetricThresholdDay{Day: key, Value: preview.Total, SampleSize: preview.SampleSize}
		switch {
		case point.Value == nil:
			point.Status = "missing"
			result.MissingDays++
		case preview.InsufficientSample:
			point.Status = "insufficient"
			result.InsufficientDays++
		default:
			point.Status = "not_triggered"
			result.EvaluatedDays++
			if *preview.ThresholdTriggered {
				point.Status = "triggered"
				result.TriggeredDays++
			}
		}
		result.Days = append(result.Days, point)
	}
	return result, nil
}
