package usecase

import (
	"context"
	"errors"
	"fmt"
	"strconv"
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
	Filters   *domain.MetricFilters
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
	if input.GroupBy == "employee" || input.Filters != nil {
		return u.previewEmployeeMetrics(queryCtx, companyID, input)
	}
	stats, err := u.GetDashboard(queryCtx, companyID, input.From, input.To)
	if err != nil {
		return nil, err
	}
	if stats == nil {
		return nil, errors.New("dashboard repository returned no metric data")
	}

	return input.preview(dashboardMetricValues(stats))
}

func (u *AccountDailyStatsUsecase) previewEmployeeMetrics(ctx context.Context, companyID int64, input MetricPreviewInput) (*domain.MetricPreview, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: company_id must be a positive number", domain.ErrValidation)
	}
	if err := u.requireCompanyOwner(ctx, companyID); err != nil {
		return nil, err
	}
	repo, ok := u.repo.(EmployeeMetricsRepository)
	if !ok {
		return nil, errors.New("employee metrics repository is not configured")
	}
	var filters domain.MetricFilters
	if input.Filters != nil {
		filters = *input.Filters
	}
	filters.IncludeCurrentOverdue = input.Metric == domain.MetricUnansweredChats || formulaUsesCurrentOverdue(input.Formula)
	rows, err := repo.GetEmployeeMetrics(ctx, companyID, input.From, input.To, filters)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, errors.New("employee metrics repository returned no metric data")
	}
	// Compute ratios and weighted averages from the combined observations.
	result, err := input.preview(assignmentMetricValues(rows.Total))
	if err != nil || input.GroupBy != "employee" {
		return result, err
	}
	for _, employee := range rows.Employees {
		values := assignmentMetricValues(employee)
		value, err := input.evaluate(values)
		if err != nil {
			return nil, err
		}
		result.Series = append(result.Series, domain.MetricSeriesPoint{
			Key: strconv.FormatInt(employee.EmployeeID, 10), Label: employee.EmployeeName, Value: value,
			Operands: formulaOperands(input.Formula, values),
		})
	}
	if len(filters.AccountIDs) == 1 {
		result.Assignments = rows.Assignments
	}
	return result, nil
}

func formulaUsesCurrentOverdue(f *domain.MetricFormula) bool {
	return f != nil && (f.Metric == domain.MetricUnansweredChats ||
		formulaUsesCurrentOverdue(f.Left) || formulaUsesCurrentOverdue(f.Right))
}

func formulaOperands(formula *domain.MetricFormula, values map[domain.MetricKey]float64) map[domain.MetricKey]*float64 {
	if formula == nil {
		return nil
	}
	operands := make(map[domain.MetricKey]*float64)
	var visit func(*domain.MetricFormula)
	visit = func(f *domain.MetricFormula) {
		if f == nil {
			return
		}
		if f.Metric != "" {
			if value, ok := values[f.Metric]; ok {
				operands[f.Metric] = &value
			} else {
				operands[f.Metric] = nil
			}
			return
		}
		visit(f.Left)
		visit(f.Right)
	}
	visit(formula)
	return operands
}

func (input MetricPreviewInput) evaluate(values map[domain.MetricKey]float64) (*float64, error) {
	if input.Formula != nil {
		return input.Formula.Evaluate(values)
	}
	value, measured := values[input.Metric]
	if !measured {
		return nil, nil
	}
	return &value, nil
}

func (input MetricPreviewInput) preview(values map[domain.MetricKey]float64) (*domain.MetricPreview, error) {
	total, err := input.evaluate(values)
	if err != nil {
		return nil, err
	}
	result := &domain.MetricPreview{
		Metric: input.Metric,
		Total:  total,
		Unit:   "count",
		Series: make([]domain.MetricSeriesPoint, 0),
	}
	if input.Formula != nil {
		result.Unit = "number"
		result.Operands = formulaOperands(input.Formula, values)
	} else if input.Metric == domain.MetricAvgResponseTime {
		result.Unit = "seconds"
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
	if input.GroupBy != "" && input.GroupBy != "none" && input.GroupBy != "employee" {
		return fmt.Errorf("%w: unsupported metric grouping %q", domain.ErrValidation, input.GroupBy)
	}
	if f := input.Filters; f != nil {
		if f.EmployeeIDs == nil && f.AccountIDs == nil {
			return fmt.Errorf("%w: filters require employee_ids or account_ids", domain.ErrValidation)
		}
		if err := validateMetricIDs("employee_ids", f.EmployeeIDs); err != nil {
			return err
		}
		if err := validateMetricIDs("account_ids", f.AccountIDs); err != nil {
			return err
		}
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

func validateMetricIDs(name string, ids []int64) error {
	if ids == nil {
		return nil
	}
	if len(ids) == 0 || len(ids) > 200 {
		return fmt.Errorf("%w: %s must contain between 1 and 200 IDs", domain.ErrValidation, name)
	}
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			return fmt.Errorf("%w: %s requires distinct positive IDs", domain.ErrValidation, name)
		}
		seen[id] = true
	}
	return nil
}

func asMetricDate(value time.Time) time.Time {
	year, month, day := value.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

func dashboardMetricValues(stats *domain.DashboardStats) map[domain.MetricKey]float64 {
	values := assignmentMetricValues(domain.AssignmentMetrics{
		MessagesIn: stats.MessagesIn, MessagesOut: stats.MessagesOut,
		ActiveChats: stats.ActiveChats, NewContacts: stats.NewContacts, UnansweredChats: stats.UnansweredChats,
	})
	// A positive legacy average is evidence of a measured reply even without a count.
	if stats.ResponseCount > 0 || stats.AvgResponseTime > 0 {
		values[domain.MetricAvgResponseTime] = stats.AvgResponseTime.Seconds()
	}
	return values
}

func assignmentMetricValues(stats domain.AssignmentMetrics) map[domain.MetricKey]float64 {
	incoming := float64(stats.MessagesIn)
	outgoing := float64(stats.MessagesOut)
	values := map[domain.MetricKey]float64{
		domain.MetricMessagesIn:      incoming,
		domain.MetricMessagesOut:     outgoing,
		domain.MetricTotalMessages:   incoming + outgoing,
		domain.MetricActiveChats:     float64(stats.ActiveChats),
		domain.MetricNewContacts:     float64(stats.NewContacts),
		domain.MetricUnansweredChats: float64(stats.UnansweredChats),
	}
	if stats.ResponseCount > 0 {
		values[domain.MetricAvgResponseTime] = stats.AvgResponseSeconds
	}
	return values
}
