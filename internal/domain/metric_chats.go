package domain

import "time"

type MetricChat struct {
	ChatID       int64  `json:"chat_id" db:"chat_id"`
	ContactName  string `json:"contact_name" db:"contact_name"`
	AccountLabel string `json:"account_label" db:"account_label"`
}

type MetricChatPage struct {
	Chats       []MetricChat `json:"chats"`
	NextAfterID int64        `json:"next_after_id,omitempty"`
}

type MetricChatQuery struct {
	From, To          time.Time
	Filters           MetricFilters
	GroupBy, GroupKey string
	Metrics           []MetricKey
	AfterID           int64
	Limit             int
}
