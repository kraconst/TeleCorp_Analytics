package domain

import "time"

const MaxMetricWidgets = 50

type MetricWidgetQuery struct {
	From            string           `json:"from"`
	To              string           `json:"to"`
	GroupBy         string           `json:"group_by,omitempty"`
	ComparePrevious bool             `json:"compare_previous,omitempty"`
	Metric          MetricKey        `json:"metric,omitempty"`
	Formula         *MetricFormula   `json:"formula,omitempty"`
	Threshold       *MetricThreshold `json:"threshold,omitempty"`
	Filters         *MetricFilters   `json:"filters,omitempty"`
}

type MetricWidget struct {
	ID        int64             `json:"id" db:"id"`
	CompanyID int64             `json:"company_id" db:"company_id"`
	Title     string            `json:"title" db:"title"`
	ChartType string            `json:"chart_type" db:"chart_type"`
	Position  int               `json:"position" db:"position"`
	Query     MetricWidgetQuery `json:"query" db:"query_config"`
	CreatedAt time.Time         `json:"created_at" db:"created_at"`
	UpdatedAt time.Time         `json:"updated_at" db:"updated_at"`
}

type MetricWidgetPatch struct {
	Title     *string            `json:"title,omitempty"`
	ChartType *string            `json:"chart_type,omitempty"`
	Position  *int               `json:"position,omitempty"`
	Query     *MetricWidgetQuery `json:"query,omitempty"`
}
