package domain

import (
	"errors"
	"math"
	"testing"
)

func metricLiteral(value float64) *MetricFormula {
	return &MetricFormula{Value: &value}
}

func TestResponseAndChatMetricKeys(t *testing.T) {
	for name, key := range map[string]MetricKey{
		"max_response_time": MetricMaxResponseTime,
		"total_chats":       MetricTotalChats,
		"overdue_share":     MetricOverdueShare,
	} {
		if string(key) != name || !key.IsValid() {
			t.Fatalf("expected supported metric %q, got %q", name, key)
		}
		formula := MetricFormula{Metric: key}
		result, err := formula.Evaluate(map[MetricKey]float64{key: 0})
		if err != nil || result == nil || *result != 0 {
			t.Fatalf("expected measured zero for %s, got %v, %v", name, result, err)
		}
		result, err = formula.Evaluate(nil)
		if result != nil || err != nil {
			t.Fatalf("expected missing value for %s, got %v, %v", name, result, err)
		}
	}
}

func TestMetricFormulaEvaluate(t *testing.T) {
	// (12 - 4) * 3 / (2 + 4)
	formula := &MetricFormula{
		Op: MetricDivide,
		Left: &MetricFormula{
			Op: MetricMultiply,
			Left: &MetricFormula{
				Op:    MetricSubtract,
				Left:  &MetricFormula{Metric: MetricMessagesIn},
				Right: &MetricFormula{Metric: MetricMessagesOut},
			},
			Right: metricLiteral(3),
		},
		Right: &MetricFormula{Op: MetricAdd, Left: metricLiteral(2), Right: metricLiteral(4)},
	}
	actual, err := formula.Evaluate(map[MetricKey]float64{MetricMessagesIn: 12, MetricMessagesOut: 4})
	if err != nil || actual == nil || *actual != 4 {
		t.Fatalf("Evaluate() = %v, %v; want 4, nil", actual, err)
	}
}

func TestMetricFormulaValidate(t *testing.T) {
	leaf := metricLiteral(1)
	cycle := &MetricFormula{Op: MetricAdd, Right: leaf}
	cycle.Left = cycle
	deep := leaf
	for level := 1; level < metricFormulaMaxDepth; level++ {
		deep = &MetricFormula{Op: MetricAdd, Left: deep, Right: leaf}
	}
	full := leaf
	for nodes := 1; nodes < metricFormulaMaxNodes; nodes = nodes*2 + 1 {
		full = &MetricFormula{Op: MetricAdd, Left: full, Right: full}
	}
	for _, formula := range []*MetricFormula{deep, full} {
		if err := formula.Validate(); err != nil {
			t.Fatalf("formula at capacity failed validation: %v", err)
		}
	}
	tests := []struct {
		name    string
		formula *MetricFormula
	}{
		{name: "nil"},
		{name: "empty", formula: &MetricFormula{}},
		{name: "unknown metric", formula: &MetricFormula{Metric: "unknown"}},
		{name: "metric and literal", formula: &MetricFormula{Metric: MetricTotalMessages, Value: leaf.Value}},
		{name: "infinite literal", formula: metricLiteral(math.Inf(1))},
		{name: "NaN literal", formula: metricLiteral(math.NaN())},
		{name: "leaf with children", formula: &MetricFormula{Value: leaf.Value, Left: leaf}},
		{name: "unknown operator", formula: &MetricFormula{Op: "pow", Left: leaf, Right: leaf}},
		{name: "binary with metric", formula: &MetricFormula{Op: MetricAdd, Metric: MetricMessagesIn, Left: leaf, Right: leaf}},
		{name: "missing operand", formula: &MetricFormula{Op: MetricAdd, Left: leaf}},
		{name: "cycle", formula: cycle},
		{name: "depth limit", formula: &MetricFormula{Op: MetricAdd, Left: deep, Right: leaf}},
		{name: "node limit", formula: &MetricFormula{Op: MetricAdd, Left: full, Right: leaf}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := test.formula.Validate(); !errors.Is(err, ErrValidation) {
				t.Fatalf("Validate() = %v; want ErrValidation", err)
			}
			if actual, err := test.formula.Evaluate(nil); actual != nil || !errors.Is(err, ErrValidation) {
				t.Fatalf("Evaluate() = %v, %v; want nil, ErrValidation", actual, err)
			}
		})
	}
}

func TestMetricFormulaEvaluateUnavailableValues(t *testing.T) {
	metric := &MetricFormula{Metric: MetricNewContacts}
	tests := []struct {
		name    string
		formula *MetricFormula
		values  map[MetricKey]float64
	}{
		{name: "missing input", formula: &MetricFormula{Op: MetricMultiply, Left: metric, Right: metricLiteral(0)}},
		{name: "invalid input", formula: metric, values: map[MetricKey]float64{MetricNewContacts: math.NaN()}},
		{name: "zero denominator", formula: &MetricFormula{Op: MetricDivide, Left: metricLiteral(2), Right: metricLiteral(math.Copysign(0, -1))}},
		{name: "overflow", formula: &MetricFormula{Op: MetricMultiply, Left: metricLiteral(math.MaxFloat64), Right: metricLiteral(2)}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if actual, err := test.formula.Evaluate(test.values); actual != nil || err != nil {
				t.Fatalf("Evaluate() = %v, %v; want nil, nil", actual, err)
			}
		})
	}
	actual, err := metric.Evaluate(map[MetricKey]float64{MetricNewContacts: 0})
	if err != nil || actual == nil || *actual != 0 {
		t.Fatalf("Evaluate() = %v, %v; want 0, nil", actual, err)
	}
}

func TestMetricThreshold(t *testing.T) {
	below, equal, above, invalid := -1.0, 0.0, 1.0, math.Inf(-1)
	for _, test := range []struct {
		op   MetricComparison
		want [3]bool
	}{
		{MetricLessThan, [3]bool{true, false, false}},
		{MetricLessOrEqual, [3]bool{true, true, false}},
		{MetricGreaterThan, [3]bool{false, false, true}},
		{MetricGreaterOrEqual, [3]bool{false, true, true}},
	} {
		t.Run(string(test.op), func(t *testing.T) {
			threshold := MetricThreshold{Op: test.op, Value: equal}
			if err := threshold.Validate(); err != nil {
				t.Fatalf("Validate() = %v; want nil", err)
			}
			for i, value := range []*float64{&below, &equal, &above} {
				if actual := threshold.Matches(value); actual != test.want[i] {
					t.Errorf("Matches(%g) = %t; want %t", *value, actual, test.want[i])
				}
			}
			if threshold.Matches(nil) || threshold.Matches(&invalid) {
				t.Error("absent or non-finite input must not match threshold")
			}
		})
	}
	for _, threshold := range []MetricThreshold{{Op: "eq"}, {Op: MetricLessThan, Value: invalid}} {
		if err := threshold.Validate(); !errors.Is(err, ErrValidation) {
			t.Errorf("Validate(%+v) = %v; want ErrValidation", threshold, err)
		}
		if threshold.Matches(&equal) {
			t.Errorf("invalid threshold %+v matched", threshold)
		}
	}
}
