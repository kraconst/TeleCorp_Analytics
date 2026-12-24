package domain

import "time"

type AlertType string

const (
	AlertTypeNoReply      AlertType = "no_reply"
	AlertTypeComplaint    AlertType = "complaint"
	AlertTypeRefusal      AlertType = "refusal"
	AlertTypeNegative     AlertType = "negative"
	AlertTypeUrgent       AlertType = "urgent"
	AlertTypeCustom       AlertType = "custom"
	AlertTypePersonalChat AlertType = "personal_chat"
)

// Alert — уведомление о проблеме в диалоге; nil в ResolvedAt означает, что оно не обработано.
type Alert struct {
	ID            int64      `json:"id" db:"id"`
	CompanyID     int64      `json:"company_id" db:"company_id"`
	ChatID        int64      `json:"chat_id" db:"chat_id"`
	Type          AlertType  `json:"type" db:"type"`
	CreatedAt     time.Time  `json:"created_at" db:"created_at"`
	ResolvedAt    *time.Time `json:"resolved_at" db:"resolved_at"`
	RuleID        *int64     `json:"rule_id,omitempty" db:"rule_id"`
	RuleName      string     `json:"rule_name,omitempty" db:"rule_name_snapshot"`
	RuleCondition string     `json:"rule_condition,omitempty" db:"rule_condition_snapshot"`
}

// NoReplyChat описывает просроченный диалог без ответа, для которого требуется создать no_reply-алерт.
type NoReplyChat struct {
	CompanyID int64 `db:"company_id"`
	ChatID    int64 `db:"chat_id"`
}

// AlertResolvedFilter задаёт режим фильтрации алертов по статусу закрытия.
type AlertResolvedFilter string

const (
	AlertResolvedFalse AlertResolvedFilter = "false"
	AlertResolvedTrue  AlertResolvedFilter = "true"
	AlertResolvedAll   AlertResolvedFilter = "all"
)

// AlertFilter задаёт параметры фильтрации списка алертов компании.
type AlertFilter struct {
	Resolved AlertResolvedFilter `json:"resolved,omitempty"`
	Type     *AlertType          `json:"type,omitempty"`
	RuleID   *int64              `json:"rule_id,omitempty"`
}
