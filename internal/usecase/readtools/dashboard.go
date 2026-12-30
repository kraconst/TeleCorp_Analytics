package readtools

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

func (c *Catalog) dashboardStats(ctx context.Context, companyID int64, raw json.RawMessage) (domain.ToolResult, error) {
	var args struct {
		From *string `json:"from"`
		To   *string `json:"to"`
	}
	if err := dashboardInput.decode(raw, &args); err != nil {
		return domain.ToolResult{}, err
	}
	period, err := parseDateRange(args.From, args.To)
	if err != nil {
		return domain.ToolResult{}, err
	}
	// Значения по умолчанию задаются здесь, чтобы вернуть модели точный период.
	if period.to == nil {
		now := c.now().UTC()
		period.to = dayStart(&now)
	}
	if period.from == nil {
		from := period.to.AddDate(0, 0, 1-dashboardDefaultDays)
		period.from = &from
	}
	if period.from.After(*period.to) {
		return domain.ToolResult{}, invalid("argument \"from\" must not be after \"to\" (today by default)")
	}

	stats, err := c.deps.Dashboard.GetDashboard(ctx, companyID, *period.from, *period.to)
	if err != nil {
		return domain.ToolResult{}, err
	}
	if stats == nil {
		return domain.ToolResult{}, errors.New("dashboard stats are empty")
	}
	content, fits, err := encodeContent(struct {
		From        string `json:"from"`
		To          string `json:"to"`
		MessagesIn  int    `json:"messages_in"`
		MessagesOut int    `json:"messages_out"`
		ActiveChats int    `json:"active_chats"`
		NewContacts int    `json:"new_contacts"`
		// Секунды, а не наносекунды: длинное число маскируется как телефон.
		AvgResponseSeconds int64 `json:"avg_response_time_seconds"`
		UnansweredChats    int   `json:"unanswered_chats"`
	}{
		From:               period.from.Format(dateLayout),
		To:                 period.to.Format(dateLayout),
		MessagesIn:         stats.MessagesIn,
		MessagesOut:        stats.MessagesOut,
		ActiveChats:        stats.ActiveChats,
		NewContacts:        stats.NewContacts,
		AvgResponseSeconds: int64(stats.AvgResponseTime / time.Second),
		UnansweredChats:    stats.UnansweredChats,
	}, c.deps.MaxContentChars)
	if err != nil {
		return domain.ToolResult{}, err
	}
	if !fits {
		return domain.ToolResult{}, errContentLimit
	}
	return domain.ToolResult{Content: content, Chats: []domain.ToolChat{}, SensitiveValues: []string{}}, nil
}
