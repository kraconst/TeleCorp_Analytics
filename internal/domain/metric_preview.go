package domain

import (
	"fmt"
	"math"
	"time"
)

type MetricKey string

const (
	MetricMessagesIn      MetricKey = "messages_in"
	MetricMessagesOut     MetricKey = "messages_out"
	MetricTotalMessages   MetricKey = "total_messages"
	MetricActiveChats     MetricKey = "active_chats"
	MetricNewContacts     MetricKey = "new_contacts"
	MetricAvgResponseTime MetricKey = "avg_response_time"
	MetricMaxResponseTime MetricKey = "max_response_time"
	MetricTotalChats      MetricKey = "total_chats"
	MetricOverdueShare    MetricKey = "overdue_share"
	MetricUnansweredChats MetricKey = "unanswered_chats"
	MetricAlertsCount     MetricKey = "alerts_count"
)

func (key MetricKey) IsValid() bool {
	switch key {
	case MetricMessagesIn, MetricMessagesOut, MetricTotalMessages, MetricActiveChats,
		MetricNewContacts, MetricAvgResponseTime, MetricMaxResponseTime, MetricTotalChats,
		MetricOverdueShare, MetricUnansweredChats, MetricAlertsCount:
		return true
	default:
		return false
	}
}

type MetricOperator string

const (
	MetricAdd      MetricOperator = "add"
	MetricSubtract MetricOperator = "sub"
	MetricMultiply MetricOperator = "mul"
	MetricDivide   MetricOperator = "div"
)

const (
	metricFormulaMaxDepth = 8
	metricFormulaMaxNodes = 31
)

type MetricFormula struct {
	Metric MetricKey      `json:"metric,omitempty"`
	Value  *float64       `json:"value,omitempty"`
	Op     MetricOperator `json:"op,omitempty"`
	Left   *MetricFormula `json:"left,omitempty"`
	Right  *MetricFormula `json:"right,omitempty"`
}

func (f *MetricFormula) Validate() error {
	nodes := 0
	return f.validate(1, &nodes)
}

func (f *MetricFormula) validate(depth int, nodes *int) error {
	if f == nil {
		return fmt.Errorf("%w: formula node is required", ErrValidation)
	}
	*nodes = *nodes + 1
	if depth > metricFormulaMaxDepth || *nodes > metricFormulaMaxNodes {
		return fmt.Errorf("%w: formula exceeds %d levels or %d nodes", ErrValidation, metricFormulaMaxDepth, metricFormulaMaxNodes)
	}
	if f.Op == "" {
		if f.Left != nil || f.Right != nil {
			return fmt.Errorf("%w: only binary formula nodes can have operands", ErrValidation)
		}
		validMetric := f.Metric.IsValid() && f.Value == nil
		validConstant := f.Metric == "" && f.Value != nil && isFiniteMetricValue(*f.Value)
		if validMetric || validConstant {
			return nil
		}
		return fmt.Errorf("%w: formula leaf requires a supported metric or a finite constant", ErrValidation)
	}
	if f.Metric != "" || f.Value != nil {
		return fmt.Errorf("%w: binary formula node cannot specify a metric or constant", ErrValidation)
	}
	switch f.Op {
	case MetricAdd, MetricSubtract, MetricMultiply, MetricDivide:
	default:
		return fmt.Errorf("%w: unsupported formula operator %q", ErrValidation, f.Op)
	}
	if err := f.Left.validate(depth+1, nodes); err != nil {
		return err
	}
	return f.Right.validate(depth+1, nodes)
}

// Evaluate returns an absent result when a metric or finite arithmetic result is unavailable.
func (f *MetricFormula) Evaluate(values map[MetricKey]float64) (*float64, error) {
	if err := f.Validate(); err != nil {
		return nil, err
	}
	result, ok := f.evaluate(values)
	if !ok {
		return nil, nil
	}
	return &result, nil
}

func (f *MetricFormula) evaluate(values map[MetricKey]float64) (float64, bool) {
	if f.Metric != "" {
		value, ok := values[f.Metric]
		return value, ok && isFiniteMetricValue(value)
	}
	if f.Value != nil {
		return *f.Value, true
	}
	left, leftOK := f.Left.evaluate(values)
	right, rightOK := f.Right.evaluate(values)
	if !leftOK || !rightOK || f.Op == MetricDivide && right == 0 {
		return 0, false
	}
	var result float64
	switch f.Op {
	case MetricAdd:
		result = left + right
	case MetricSubtract:
		result = left - right
	case MetricMultiply:
		result = left * right
	case MetricDivide:
		result = left / right
	}
	return result, isFiniteMetricValue(result)
}

func isFiniteMetricValue(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

type MetricComparison string

const (
	MetricLessThan       MetricComparison = "lt"
	MetricLessOrEqual    MetricComparison = "lte"
	MetricGreaterThan    MetricComparison = "gt"
	MetricGreaterOrEqual MetricComparison = "gte"
)

type MetricThreshold struct {
	Notify       bool             `json:"notify,omitempty"`
	Op           MetricComparison `json:"op"`
	Value        float64          `json:"value"`
	MinSample    *int             `json:"min_sample,omitempty"`
	SampleMetric MetricKey        `json:"sample_metric,omitempty"`
}

func (t MetricThreshold) Validate() error {
	if !isFiniteMetricValue(t.Value) {
		return fmt.Errorf("%w: metric threshold must be finite", ErrValidation)
	}
	if t.MinSample != nil && (*t.MinSample < 1 || *t.MinSample > 1_000_000_000) {
		return fmt.Errorf("%w: min_sample must be between 1 and 1000000000", ErrValidation)
	}
	if t.SampleMetric != "" && (t.MinSample == nil || !t.SampleMetric.IsValid()) {
		return fmt.Errorf("%w: sample_metric requires min_sample and a supported metric", ErrValidation)
	}
	switch t.Op {
	case MetricLessThan, MetricLessOrEqual, MetricGreaterThan, MetricGreaterOrEqual:
		return nil
	default:
		return fmt.Errorf("%w: unsupported metric threshold comparison %q", ErrValidation, t.Op)
	}
}

func (t MetricThreshold) Matches(value *float64) bool {
	if value == nil || !isFiniteMetricValue(*value) || !isFiniteMetricValue(t.Value) {
		return false
	}
	switch t.Op {
	case MetricLessThan:
		return *value < t.Value
	case MetricLessOrEqual:
		return *value <= t.Value
	case MetricGreaterThan:
		return *value > t.Value
	case MetricGreaterOrEqual:
		return *value >= t.Value
	default:
		return false
	}
}

type MetricFilters struct {
	EmployeeIDs           []int64  `json:"employee_ids,omitempty"`
	AccountIDs            []int64  `json:"account_ids,omitempty"`
	Statuses              []string `json:"statuses,omitempty"`
	TagIDs                []int64  `json:"tag_ids,omitempty"`
	AlertTypes            []string `json:"alert_types,omitempty"`
	IncludeCurrentOverdue bool     `json:"-"`
	IncludeCurrentChats   bool     `json:"-"`
	IncludeMaxResponse    bool     `json:"-"`
	// MessageCountsOnly requests only MessagesIn and MessagesOut without assignment details.
	MessageCountsOnly bool `json:"-"`
}

// AssignmentMetrics counts events within the selected dates and [FromTime, ToTime).
type AssignmentMetrics struct {
	AccountID          int64      `json:"account_id" db:"account_id"`
	EmployeeID         int64      `json:"employee_id" db:"employee_id"`
	EmployeeName       string     `json:"employee_name" db:"employee_name"`
	FromTime           time.Time  `json:"from_time" db:"from_time"`
	ToTime             *time.Time `json:"to_time" db:"to_time"`
	MessagesIn         int        `json:"messages_in" db:"messages_in"`
	MessagesOut        int        `json:"messages_out" db:"messages_out"`
	ActiveChats        int        `json:"active_chats" db:"active_chats"`
	NewContacts        int        `json:"new_contacts" db:"new_contacts"`
	ResponseCount      int        `json:"response_count" db:"response_count"`
	AvgResponseSeconds float64    `json:"avg_response_seconds" db:"avg_response_seconds"`
	MaxResponseSeconds float64    `json:"max_response_seconds" db:"max_response_seconds"`
	TotalChats         int        `json:"total_chats" db:"total_chats"`
	UnansweredChats    int        `json:"unanswered_chats" db:"unanswered_chats"`
	AlertsCount        int        `json:"-" db:"alerts_count"`
}

type MetricGroups struct {
	Total  AssignmentMetrics
	Groups []MetricGroup
}

type MetricGroup struct {
	Key   string
	Label string
	Stats AssignmentMetrics
}

type EmployeeMetricRows struct {
	Total       AssignmentMetrics
	Employees   []AssignmentMetrics
	Assignments []AssignmentMetrics
}

type MetricSeriesPoint struct {
	Key      string                 `json:"key"`
	Label    string                 `json:"label"`
	Value    *float64               `json:"value"`
	Operands map[MetricKey]*float64 `json:"operands,omitempty"`
}

type MetricPreview struct {
	Metric             MetricKey               `json:"metric,omitempty"`
	Unit               string                  `json:"unit"`
	Total              *float64                `json:"total"`
	Operands           map[MetricKey]*float64  `json:"operands,omitempty"`
	Series             []MetricSeriesPoint     `json:"series"`
	Assignments        []AssignmentMetrics     `json:"assignments,omitempty"`
	ThresholdTriggered *bool                   `json:"threshold_triggered,omitempty"`
	SampleSize         *int                    `json:"sample_size,omitempty"`
	InsufficientSample bool                    `json:"insufficient_sample,omitempty"`
	Comparison         *MetricPeriodComparison `json:"comparison,omitempty"`
}

type MetricThresholdHistory struct {
	TriggeredDays    int                  `json:"triggered_days"`
	EvaluatedDays    int                  `json:"evaluated_days"`
	InsufficientDays int                  `json:"insufficient_days"`
	MissingDays      int                  `json:"missing_days"`
	Days             []MetricThresholdDay `json:"days"`
}

type MetricThresholdDay struct {
	Day        string   `json:"day"`
	Value      *float64 `json:"value"`
	SampleSize *int     `json:"sample_size,omitempty"`
	Status     string   `json:"status"`
}

type MetricPeriodComparison struct {
	From     string                 `json:"from"`
	To       string                 `json:"to"`
	Total    *float64               `json:"total"`
	Operands map[MetricKey]*float64 `json:"operands,omitempty"`
	Delta    *float64               `json:"delta"`
	Percent  *float64               `json:"percent"`
	Series   []MetricSeriesPoint    `json:"series"`
}
