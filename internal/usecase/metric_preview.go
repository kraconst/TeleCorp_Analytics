package usecase

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

const (
	metricPreviewMaxDays = 366
	metricPreviewTimeout = 10 * time.Second
)

type MetricPreviewInput struct {
	From      time.Time
	To        time.Time
	GroupBy   string
	Metric    domain.MetricKey
	Formula   *domain.MetricFormula
	Threshold *domain.MetricThreshold
}

func (u *AccountDailyStatsUsecase) PreviewMetric(ctx context.Context, companyID int64, input MetricPreviewInput) (*domain.MetricPreview, error) {
	if err := input.validate(); err != nil {
		return nil, err
	}
	queryCtx, cancel := context.WithTimeout(ctx, metricPreviewTimeout)
	defer cancel()
	stats, err := u.GetDashboard(queryCtx, companyID, input.From, input.To)
	if err != nil {
		return nil, err
	}
	if stats == nil {
		return nil, errors.New("dashboard repository returned no metric data")
	}

	values := dashboardMetricValues(stats)
	result := &domain.MetricPreview{
		Metric: input.Metric,
		Series: make([]domain.MetricSeriesPoint, 0),
	}
	if input.Formula != nil {
		result.Unit = "number"
		result.Total, err = input.Formula.Evaluate(values)
		if err != nil {
			return nil, err
		}
	} else {
		result.Unit = "count"
		if input.Metric == domain.MetricAvgResponseTime {
			result.Unit = "seconds"
		}
		value := values[input.Metric]
		result.Total = &value
	}
	if input.Threshold != nil {
		triggered := input.Threshold.Matches(result.Total)
		result.ThresholdTriggered = &triggered
	}
	return result, nil
}

func (input *MetricPreviewInput) validate() error {
	input.From = asMetricDate(input.From)
	input.To = asMetricDate(input.To)
	if input.From.IsZero() || input.To.IsZero() {
		return fmt.Errorf("%w: 'from' and 'to' dates are required", domain.ErrValidation)
	}
	fromYear, toYear := input.From.Year(), input.To.Year()
	if fromYear < 1 || fromYear > 9999 || toYear < 1 || toYear > 9999 {
		return fmt.Errorf("%w: dates must use years from 0001 through 9999", domain.ErrValidation)
	}
	if input.From.After(input.To) || !input.To.Before(input.From.AddDate(0, 0, metricPreviewMaxDays)) {
		return fmt.Errorf("%w: 'from' and 'to' must cover between 1 and %d calendar days", domain.ErrValidation, metricPreviewMaxDays)
	}
	if input.GroupBy != "" && input.GroupBy != "none" {
		return fmt.Errorf("%w: unsupported metric grouping %q", domain.ErrValidation, input.GroupBy)
	}
	if (input.Metric == "") == (input.Formula == nil) {
		return fmt.Errorf("%w: provide either 'metric' or 'formula'", domain.ErrValidation)
	}
	if input.Formula != nil {
		if err := input.Formula.Validate(); err != nil {
			return err
		}
	} else if !input.Metric.IsValid() {
		return fmt.Errorf("%w: unsupported metric %q", domain.ErrValidation, input.Metric)
	}
	if input.Threshold != nil {
		return input.Threshold.Validate()
	}
	return nil
}

func asMetricDate(value time.Time) time.Time {
	year, month, day := value.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

func dashboardMetricValues(stats *domain.DashboardStats) map[domain.MetricKey]float64 {
	incoming := float64(stats.MessagesIn)
	outgoing := float64(stats.MessagesOut)
	return map[domain.MetricKey]float64{
		domain.MetricMessagesIn:      incoming,
		domain.MetricMessagesOut:     outgoing,
		domain.MetricTotalMessages:   incoming + outgoing,
		domain.MetricActiveChats:     float64(stats.ActiveChats),
		domain.MetricNewContacts:     float64(stats.NewContacts),
		domain.MetricAvgResponseTime: stats.AvgResponseTime.Seconds(),
		domain.MetricUnansweredChats: float64(stats.UnansweredChats),
	}
}
