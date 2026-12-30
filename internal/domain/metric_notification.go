package domain

import "time"

// MetricWatch pairs an opted-in widget with its company's local calendar.
type MetricWatch struct {
	Widget   MetricWidget
	Timezone string
}

// MetricNotification snapshots the first breach of a threshold.
type MetricNotification struct {
	ID         int64            `db:"id" json:"id"`
	WidgetID   int64            `db:"widget_id" json:"widget_id"`
	Title      string           `db:"title" json:"title"`
	Day        string           `db:"day" json:"day"`
	Unit       string           `db:"unit" json:"unit"`
	Op         MetricComparison `db:"op" json:"op"`
	Threshold  float64          `db:"threshold" json:"threshold"`
	Value      float64          `db:"value" json:"value"`
	SampleSize *int             `db:"sample_size" json:"sample_size"`
	CreatedAt  time.Time        `db:"created_at" json:"created_at"`
	ResolvedAt *time.Time       `db:"resolved_at" json:"resolved_at"`
	Read       bool             `db:"read" json:"read"`
}

type MetricNotificationPage struct {
	Items        []MetricNotification `json:"items"`
	Unread       int                  `json:"unread"`
	NextBeforeID int64                `json:"next_before_id,omitempty"`
}
