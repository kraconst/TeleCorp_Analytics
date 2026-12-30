package usecase

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

const (
	metricPreviewMaxDays   = 366
	metricPreviewMaxGroups = 200
	metricPreviewTimeout   = 10 * time.Second
)

type MetricPreviewInput struct {
	From            time.Time
	To              time.Time
	GroupBy         string
	Filters         *domain.MetricFilters
	Metric          domain.MetricKey
	Formula         *domain.MetricFormula
	Threshold       *domain.MetricThreshold
	ComparePrevious bool
}

func (u *AccountDailyStatsUsecase) PreviewMetric(ctx context.Context, companyID int64, input MetricPreviewInput) (*domain.MetricPreview, error) {
	if err := input.validate(); err != nil {
		return nil, err
	}
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: company_id must be a positive number", domain.ErrValidation)
	}
	if err := u.requireCompanyOwner(ctx, companyID); err != nil {
		return nil, err
	}
	queryCtx, cancel := context.WithTimeout(ctx, metricPreviewTimeout)
	defer cancel()
	current, err := u.previewPeriod(queryCtx, companyID, input)
	if err != nil || !input.ComparePrevious {
		return current, err
	}
	input.From, input.To = input.previousPeriod()
	previous, err := u.previewPeriod(queryCtx, companyID, input)
	if err != nil {
		return nil, fmt.Errorf("previous period: %w", err)
	}
	comparison := &domain.MetricPeriodComparison{
		From: input.From.Format(time.DateOnly), To: input.To.Format(time.DateOnly),
		Total: previous.Total, Series: previous.Series, Operands: previous.Operands,
	}
	if current.Total != nil && previous.Total != nil {
		delta := *current.Total - *previous.Total
		if !math.IsInf(delta, 0) && !math.IsNaN(delta) {
			comparison.Delta = &delta
			if *previous.Total != 0 {
				percent := delta / math.Abs(*previous.Total) * 100
				if !math.IsInf(percent, 0) && !math.IsNaN(percent) {
					comparison.Percent = &percent
				}
			}
		}
	}
	current.Comparison = comparison
	return current, nil
}

func (input MetricPreviewInput) previousPeriod() (time.Time, time.Time) {
	// Both dates are calendar labels normalized to UTC midnight, independent of DST.
	days := int(input.To.Sub(input.From)/(24*time.Hour)) + 1
	return input.From.AddDate(0, 0, -days), input.From.AddDate(0, 0, -1)
}

// Derive the required event streams from every operand without changing a saved query.
func (input MetricPreviewInput) eventFilters(keys map[domain.MetricKey]*float64) domain.MetricFilters {
	var filters domain.MetricFilters
	if input.Filters != nil {
		filters = *input.Filters
	}
	filters.MessageCountsOnly = false
	_, share := keys[domain.MetricOverdueShare]
	_, chats := keys[domain.MetricTotalChats]
	_, overdue := keys[domain.MetricUnansweredChats]
	filters.IncludeCurrentChats = chats || share
	filters.IncludeCurrentOverdue = overdue || share
	_, filters.IncludeMaxResponse = keys[domain.MetricMaxResponseTime]
	return filters
}

func (u *AccountDailyStatsUsecase) previewPeriod(ctx context.Context, companyID int64, input MetricPreviewInput) (*domain.MetricPreview, error) {
	keys := input.metricKeys()
	_, alerts := keys[domain.MetricAlertsCount]
	filters := input.eventFilters(keys)
	// Daily aggregates do not retain individual reply durations or the current chat population.
	if input.GroupBy == "none" && !alerts && input.Filters == nil && !filters.IncludeMaxResponse && !filters.IncludeCurrentChats {
		stats, err := u.repo.GetDashboard(ctx, companyID, input.From, input.To)
		if err != nil {
			return nil, err
		}
		if stats == nil {
			return nil, errors.New("dashboard repository returned no metric data")
		}
		return input.preview(dashboardMetrics(stats))
	}
	if input.GroupBy == "employee" || input.GroupBy == "none" && !alerts && input.Filters != nil {
		// A single account can expose all assignment metrics, even for a message count.
		filters.MessageCountsOnly = len(filters.AccountIDs) != 1 && onlyMessageCounts(keys)
		return u.previewEmployeeMetrics(ctx, companyID, input, filters)
	}
	repo, ok := u.repo.(MetricGroupsRepository)
	if !ok {
		return nil, errors.New("metric groups repository is not configured")
	}
	rows, err := repo.GetMetricGroups(ctx, companyID, input.From, input.To, input.GroupBy, filters)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, errors.New("metric groups repository returned no metric data")
	}
	result, err := input.preview(rows.Total)
	if err != nil || input.GroupBy == "none" {
		return result, err
	}
	for _, group := range rows.Groups {
		if err := input.appendGroup(result, group.Key, group.Label, group.Stats); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func onlyMessageCounts(keys map[domain.MetricKey]*float64) bool {
	for key := range keys {
		switch key {
		case domain.MetricMessagesIn, domain.MetricMessagesOut, domain.MetricTotalMessages:
		default:
			return false
		}
	}
	return len(keys) > 0
}

func (u *AccountDailyStatsUsecase) previewEmployeeMetrics(ctx context.Context, companyID int64, input MetricPreviewInput, filters domain.MetricFilters) (*domain.MetricPreview, error) {
	repo, ok := u.repo.(EmployeeMetricsRepository)
	if !ok {
		return nil, errors.New("employee metrics repository is not configured")
	}
	rows, err := repo.GetEmployeeMetrics(ctx, companyID, input.From, input.To, filters)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, errors.New("employee metrics repository returned no metric data")
	}
	// Compute ratios and weighted averages from the combined observations.
	result, err := input.preview(rows.Total)
	if err != nil || input.GroupBy != "employee" {
		return result, err
	}
	for _, employee := range rows.Employees {
		if err := input.appendGroup(result, strconv.FormatInt(employee.EmployeeID, 10), employee.EmployeeName, employee); err != nil {
			return nil, err
		}
	}
	if len(filters.AccountIDs) == 1 {
		result.Assignments = rows.Assignments
	}
	return result, nil
}

func (input MetricPreviewInput) appendGroup(result *domain.MetricPreview, key, label string, stats domain.AssignmentMetrics) error {
	if len(result.Series) >= metricPreviewMaxGroups {
		return fmt.Errorf("%w: too many metric groups", domain.ErrValidation)
	}
	values := assignmentMetricValues(stats)
	value, err := input.evaluate(values)
	if err != nil {
		return err
	}
	result.Series = append(result.Series, domain.MetricSeriesPoint{
		Key: key, Label: label, Value: value, Operands: formulaOperands(input.Formula, values),
	})
	return nil
}

func (input MetricPreviewInput) metricKeys() map[domain.MetricKey]*float64 {
	if input.Formula == nil {
		return map[domain.MetricKey]*float64{input.Metric: nil}
	}
	return formulaOperands(input.Formula, nil)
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

func (input MetricPreviewInput) preview(stats domain.AssignmentMetrics) (*domain.MetricPreview, error) {
	values := assignmentMetricValues(stats)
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
	} else if input.Metric == domain.MetricAvgResponseTime || input.Metric == domain.MetricMaxResponseTime {
		result.Unit = "seconds"
	} else if input.Metric == domain.MetricOverdueShare {
		result.Unit = "percent"
	}
	if input.Threshold != nil {
		if min := input.Threshold.MinSample; min != nil {
			key := input.Threshold.SampleMetric
			var size int
			switch key {
			case domain.MetricAvgResponseTime, domain.MetricMaxResponseTime:
				size = stats.ResponseCount
			case domain.MetricOverdueShare:
				size = stats.TotalChats
			default:
				size = int(values[key])
			}
			result.SampleSize = &size
			result.InsufficientSample = total != nil && size < *min
		}
		triggered := !result.InsufficientSample && input.Threshold.Matches(result.Total)
		result.ThresholdTriggered = &triggered
	}
	return result, nil
}

func (input *MetricPreviewInput) validate() error {
	return input.validateQuery(false)
}

func (input *MetricPreviewInput) validateQuery(history bool) error {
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
	if input.ComparePrevious {
		if from, _ := input.previousPeriod(); from.Year() < 1 {
			return fmt.Errorf("%w: previous period out of range", domain.ErrValidation)
		}
	}
	switch input.GroupBy {
	case "":
		input.GroupBy = "none"
	case "day":
		if !history && !input.To.Before(input.From.AddDate(0, 0, metricPreviewMaxGroups)) {
			return fmt.Errorf("%w: too many daily groups", domain.ErrValidation)
		}
	case "none", "employee", "week", "account", "status", "tag", "alert_type":
	default:
		return fmt.Errorf("%w: unsupported metric grouping %q", domain.ErrValidation, input.GroupBy)
	}
	if f := input.Filters; f != nil {
		if f.EmployeeIDs == nil && f.AccountIDs == nil && f.TagIDs == nil && f.Statuses == nil && f.AlertTypes == nil {
			return fmt.Errorf("%w: filters require at least one list", domain.ErrValidation)
		}
		positive := func(id int64) bool { return id > 0 }
		if err := validateMetricFilter("employee_ids", f.EmployeeIDs, positive); err != nil {
			return err
		}
		if err := validateMetricFilter("account_ids", f.AccountIDs, positive); err != nil {
			return err
		}
		if err := validateMetricFilter("tag_ids", f.TagIDs, positive); err != nil {
			return err
		}
		if err := validateMetricFilter("statuses", f.Statuses, func(s string) bool { return isValidChatStatus(domain.ChatStatus(s)) }); err != nil {
			return err
		}
		if err := validateMetricFilter("alert_types", f.AlertTypes, validMetricAlertType); err != nil {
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
	keys := input.metricKeys()
	if history || input.ComparePrevious || input.GroupBy == "day" || input.GroupBy == "week" {
		for _, key := range []domain.MetricKey{domain.MetricUnansweredChats, domain.MetricTotalChats, domain.MetricOverdueShare} {
			if _, current := keys[key]; current {
				return fmt.Errorf("%w: %s has no historical snapshots", domain.ErrValidation, key)
			}
		}
	}
	if _, alerts := keys[domain.MetricAlertsCount]; alerts {
		if len(keys) != 1 || input.GroupBy != "none" && input.GroupBy != "alert_type" {
			return fmt.Errorf("%w: alerts_count requires only alert metrics and none or alert_type grouping", domain.ErrValidation)
		}
	} else if input.GroupBy == "alert_type" {
		return fmt.Errorf("%w: alert_type requires alerts_count", domain.ErrValidation)
	}
	if input.Threshold != nil {
		return input.validateThreshold(keys)
	}
	return nil
}

func validMetricAlertType(value string) bool {
	t := domain.AlertType(value)
	return t == domain.AlertTypeCustom || isValidAlertType(t)
}

func validateMetricFilter[T comparable](name string, values []T, valid func(T) bool) error {
	if values == nil {
		return nil
	}
	if len(values) == 0 || len(values) > 200 {
		return fmt.Errorf("%w: %s must contain between 1 and 200 values", domain.ErrValidation, name)
	}
	seen := make(map[T]bool, len(values))
	for _, value := range values {
		if !valid(value) || seen[value] {
			return fmt.Errorf("%w: invalid or duplicate value in %s", domain.ErrValidation, name)
		}
		seen[value] = true
	}
	return nil
}

func asMetricDate(value time.Time) time.Time {
	year, month, day := value.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

func dashboardMetrics(stats *domain.DashboardStats) domain.AssignmentMetrics {
	count := stats.ResponseCount
	// A positive legacy average is evidence of a measured reply even without a count.
	if count == 0 && stats.AvgResponseTime > 0 {
		count = 1
	}
	return domain.AssignmentMetrics{
		ResponseCount: count, AvgResponseSeconds: stats.AvgResponseTime.Seconds(),
		MessagesIn: stats.MessagesIn, MessagesOut: stats.MessagesOut,
		ActiveChats: stats.ActiveChats, NewContacts: stats.NewContacts, UnansweredChats: stats.UnansweredChats,
	}
}

func assignmentMetricValues(stats domain.AssignmentMetrics) map[domain.MetricKey]float64 {
	incoming := float64(stats.MessagesIn)
	outgoing := float64(stats.MessagesOut)
	values := map[domain.MetricKey]float64{
		domain.MetricMessagesIn:      incoming,
		domain.MetricMessagesOut:     outgoing,
		domain.MetricTotalMessages:   incoming + outgoing,
		domain.MetricActiveChats:     float64(stats.ActiveChats),
		domain.MetricTotalChats:      float64(stats.TotalChats),
		domain.MetricNewContacts:     float64(stats.NewContacts),
		domain.MetricUnansweredChats: float64(stats.UnansweredChats),
		domain.MetricAlertsCount:     float64(stats.AlertsCount),
	}
	if stats.ResponseCount > 0 {
		values[domain.MetricAvgResponseTime] = stats.AvgResponseSeconds
		values[domain.MetricMaxResponseTime] = stats.MaxResponseSeconds
	}
	if stats.TotalChats > 0 {
		values[domain.MetricOverdueShare] = 100 * float64(stats.UnansweredChats) / float64(stats.TotalChats)
	}
	return values
}
