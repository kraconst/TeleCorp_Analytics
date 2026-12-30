package readtools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

func (c *Catalog) searchChats(ctx context.Context, companyID int64, raw json.RawMessage) (domain.ToolResult, error) {
	var args struct {
		Query       string  `json:"query"`
		Status      *string `json:"status"`
		Tag         *string `json:"tag"`
		Unanswered  bool    `json:"unanswered"`
		Problematic bool    `json:"problematic"`
		From        *string `json:"from"`
		To          *string `json:"to"`
		Limit       *int    `json:"limit"`
	}
	in := searchChatsInput
	if err := in.decode(raw, &args); err != nil {
		return domain.ToolResult{}, err
	}
	if err := errors.Join(textArg("query", args.Query), in.enumArg("status", args.Status)); err != nil {
		return domain.ToolResult{}, err
	}
	limit, err := in.intArg("limit", args.Limit)
	if err != nil {
		return domain.ToolResult{}, err
	}
	period, err := parseDateRange(args.From, args.To)
	if err != nil {
		return domain.ToolResult{}, err
	}
	filter := domain.ChatFilter{
		CompanyID:       companyID,
		Query:           strings.TrimSpace(args.Query),
		UnansweredOnly:  args.Unanswered,
		ProblematicOnly: args.Problematic,
		From:            period.from,
		To:              period.to,
		Limit:           limit,
	}
	if args.Status != nil {
		status := domain.ChatStatus(*args.Status)
		filter.Status = &status
	}
	if args.Tag != nil {
		// Запятая в фильтре usecase означает список, а инструмент принимает один тег.
		if strings.TrimSpace(*args.Tag) == "" || strings.Contains(*args.Tag, ",") {
			return domain.ToolResult{}, invalid("argument \"tag\" must be a single tag slug")
		}
		filter.Tags = []string{*args.Tag}
	}

	chats, err := c.deps.Chats.ListByFilter(ctx, filter)
	if err != nil {
		return domain.ToolResult{}, err
	}
	ids := make([]int64, 0, len(chats))
	for _, chat := range chats[:min(len(chats), limit)] {
		ids = append(ids, chat.ID)
	}
	details, err := c.loadChats(ctx, companyID, ids)
	if err != nil {
		return domain.ToolResult{}, err
	}

	views := make([]chatView, 0, len(ids))
	found := make([]domain.ToolChat, 0, len(ids))
	contacts := make([]*domain.Contact, 0, len(ids))
	reason := filterReason(filter)
	for _, id := range ids {
		d, ok := details[id]
		if !ok {
			continue
		}
		views = append(views, newChatView(d))
		found = append(found, newToolChat(d, reason))
		contacts = append(contacts, d.Contact)
	}
	content, kept, err := fitItems(views, c.deps.MaxContentChars, func(items []chatView, cut bool) any {
		return struct {
			Chats     []chatView `json:"chats"`
			Truncated bool       `json:"truncated"`
		}{items, cut}
	})
	if err != nil {
		return domain.ToolResult{}, err
	}
	return domain.ToolResult{Content: content, Chats: found[:kept], SensitiveValues: sensitiveValues(content, contacts)}, nil
}

// filterReason описывает, каким условиям поиска соответствует чат.
func filterReason(f domain.ChatFilter) string {
	var parts []string
	if f.Status != nil {
		parts = append(parts, "статус «"+statusLabels[*f.Status]+"»")
	}
	if len(f.Tags) > 0 {
		parts = append(parts, "тег «"+strings.TrimSpace(f.Tags[0])+"»")
	}
	if f.UnansweredOnly {
		parts = append(parts, "ждёт ответа")
	}
	if f.ProblematicOnly {
		parts = append(parts, "проблемный")
	}
	if f.From != nil {
		parts = append(parts, "активность с "+f.From.Format(dateLayout))
	}
	if f.To != nil {
		parts = append(parts, "активность по "+f.To.Format(dateLayout))
	}
	// Запрос последним: при обрезке длинной причины теряется только он.
	if f.Query != "" {
		parts = append(parts, "запрос «"+f.Query+"»")
	}
	if len(parts) == 0 {
		return "Недавно активный чат"
	}
	return "Соответствует фильтрам: " + strings.Join(parts, ", ")
}

// loadChats дочитывает карточки уникальных чатов. Чаты, доступ к которым
// пропал после первого запроса, в результат не попадают.
func (c *Catalog) loadChats(ctx context.Context, companyID int64, ids []int64) (map[int64]*usecase.ChatDetails, error) {
	details := make(map[int64]*usecase.ChatDetails, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		d, err := c.loadChat(ctx, companyID, id)
		if errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrForbidden) {
			continue
		}
		if err != nil {
			return nil, err
		}
		details[id] = d
	}
	return details, nil
}

func (c *Catalog) loadChat(ctx context.Context, companyID, id int64) (*usecase.ChatDetails, error) {
	d, err := c.deps.Chats.GetDetails(ctx, companyID, id)
	if err != nil {
		return nil, err
	}
	if d == nil || slices.ContainsFunc(d.Tags, domain.Tag.IsConfirmedPersonal) {
		return nil, fmt.Errorf("%w: chat not found", domain.ErrNotFound)
	}
	return d, nil
}
