package domain

import "time"

const MaxActiveAlertRules = 50

// AlertRule defines a company-owned condition evaluated by the AI integration.
type AlertRule struct {
	ID        int64     `json:"id" db:"id"`
	CompanyID int64     `json:"company_id" db:"company_id"`
	Name      string    `json:"name" db:"name"`
	Condition string    `json:"condition" db:"condition"`
	IsActive  bool      `json:"is_active" db:"is_active"`
	Revision  int64     `json:"-" db:"revision"`
	CreatedAt time.Time `json:"created_at" db:"created_at"`
	UpdatedAt time.Time `json:"updated_at" db:"updated_at"`
}

type AlertRulePatch struct {
	Name      *string `json:"name,omitempty"`
	Condition *string `json:"condition,omitempty"`
	IsActive  *bool   `json:"is_active,omitempty"`
}

// CustomAlertMatch ties an evaluated rule revision to the message that triggered it.
type CustomAlertMatch struct {
	RuleID       int64
	RuleRevision int64
	MessageID    int64
}
