package readtools

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/kraconst/GO_server/internal/domain"
)

type alertView struct {
	RuleID          *int64            `json:"rule_id,omitempty"`
	RuleName        string            `json:"rule_name,omitempty"`
	RuleCondition   string            `json:"rule_condition,omitempty"`
	ID              int64             `json:"id"`
	Type            domain.AlertType  `json:"type"`
	ChatID          int64             `json:"chat_id"`
	ContactName     string            `json:"contact_name"`
	ContactUsername string            `json:"contact_username,omitempty"`
	ChatStatus      domain.ChatStatus `json:"chat_status"`
	CreatedAt       string            `json:"created_at"`
	ResolvedAt      string            `json:"resolved_at,omitempty"`
}

func (c *Catalog) listAlerts(ctx context.Context, companyID int64, raw json.RawMessage) (domain.ToolResult, error) {
	var args struct {
		Resolved *string `json:"resolved"`
		Type     *string `json:"type"`
	}
	in := listAlertsInput
	if err := in.decode(raw, &args); err != nil {
		return domain.ToolResult{}, err
	}
	if err := errors.Join(in.enumArg("resolved", args.Resolved), in.enumArg("type", args.Type)); err != nil {
		return domain.ToolResult{}, err
	}
	filter := domain.AlertFilter{Resolved: domain.AlertResolvedFalse}
	if args.Resolved != nil {
		filter.Resolved = domain.AlertResolvedFilter(*args.Resolved)
	}
	if args.Type != nil {
		alertType := domain.AlertType(*args.Type)
		filter.Type = &alertType
	}

	allAlerts, err := c.deps.Alerts.ListByCompany(ctx, companyID, filter)
	if err != nil {
		return domain.ToolResult{}, err
	}
	// Служебные уведомления владельца исключаем даже из общего счётчика.
	total := 0
	alerts := make([]domain.Alert, 0, min(len(allAlerts), maxAlerts))
	ids := make([]int64, 0, cap(alerts))
	for _, alert := range allAlerts {
		if alert.Type == domain.AlertTypePersonalChat {
			continue
		}
		total++
		if len(alerts) < maxAlerts {
			alerts = append(alerts, alert)
			ids = append(ids, alert.ChatID)
		}
	}
	details, err := c.loadChats(ctx, companyID, ids)
	if err != nil {
		return domain.ToolResult{}, err
	}

	views := make([]alertView, 0, len(alerts))
	contacts := make([]*domain.Contact, 0, len(alerts))
	for _, alert := range alerts {
		d, ok := details[alert.ChatID]
		if !ok {
			// Доступ к чату отозван: алерт не учитывается и в total.
			total--
			continue
		}
		view := alertView{
			ID:          alert.ID,
			Type:        alert.Type,
			ChatID:      alert.ChatID,
			ContactName: contactName(d.Contact),
			ChatStatus:  d.Status,
			CreatedAt:   formatTime(alert.CreatedAt),
		}
		if d.Contact != nil {
			view.ContactUsername = clip(d.Contact.Username, maxNameRunes)
		}
		if alert.Type == domain.AlertTypeCustom {
			view.RuleID = alert.RuleID
			view.RuleName = alert.RuleName
			view.RuleCondition = alert.RuleCondition
		}
		if alert.ResolvedAt != nil {
			view.ResolvedAt = formatTime(*alert.ResolvedAt)
		}
		views = append(views, view)
		contacts = append(contacts, d.Contact)
	}
	content, kept, err := fitItems(views, c.deps.MaxContentChars, func(items []alertView, _ bool) any {
		return struct {
			Alerts    []alertView `json:"alerts"`
			Total     int         `json:"total"`
			Truncated bool        `json:"truncated"`
		}{items, total, len(items) < total}
	})
	if err != nil {
		return domain.ToolResult{}, err
	}

	chats := make([]domain.ToolChat, 0, len(details))
	views = views[:kept]
	for _, view := range views {
		if !slices.ContainsFunc(chats, func(chat domain.ToolChat) bool { return chat.ID == view.ChatID }) {
			chats = append(chats, newToolChat(details[view.ChatID], alertReason(view.ChatID, views)))
		}
	}
	return domain.ToolResult{Content: content, Chats: chats, SensitiveValues: sensitiveValues(content, contacts)}, nil
}

// alertReason перечисляет разные типы алертов чата; закрытые помечаются.
func alertReason(chatID int64, alerts []alertView) string {
	var labels []string
	for _, alert := range alerts {
		if alert.ChatID != chatID {
			continue
		}
		label := alertLabels[alert.Type]
		if alert.Type == domain.AlertTypeCustom && alert.RuleName != "" {
			label = alert.RuleName
		}
		if label == "" {
			label = string(alert.Type)
		}
		if alert.ResolvedAt != "" {
			label += " (закрыт)"
		}
		if !slices.Contains(labels, label) {
			labels = append(labels, label)
		}
	}
	return "Алерт: " + strings.Join(labels, ", ")
}
