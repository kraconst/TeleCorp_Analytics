package readtools

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
)

type messageHitView struct {
	ChatID      int64             `json:"chat_id"`
	ContactName string            `json:"contact_name"`
	Status      domain.ChatStatus `json:"status"`
	SentAt      string            `json:"sent_at"`
	Snippet     string            `json:"snippet"`
	// SnippetTruncated — показано только начало сообщения; Snippet может быть пустым.
	SnippetTruncated bool `json:"snippet_truncated,omitempty"`
}

func (c *Catalog) searchMessages(ctx context.Context, companyID int64, raw json.RawMessage) (domain.ToolResult, error) {
	var args struct {
		Query string  `json:"query"`
		Mode  *string `json:"mode"`
		From  *string `json:"from"`
		To    *string `json:"to"`
		Limit *int    `json:"limit"`
	}
	in := searchMessagesInput
	if err := in.decode(raw, &args); err != nil {
		return domain.ToolResult{}, err
	}
	if err := errors.Join(textArg("query", args.Query), in.enumArg("mode", args.Mode)); err != nil {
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
	query := domain.MessageSearchQuery{
		Query: args.Query, Mode: domain.SearchModeAuto, From: period.from, To: period.to, Limit: limit,
	}
	if args.Mode != nil {
		query.Mode = domain.SearchMode(*args.Mode)
	}

	result, err := c.deps.Search.Search(ctx, companyID, query)
	if err != nil {
		return domain.ToolResult{}, err
	}
	hits := result.Items[:min(len(result.Items), limit)]
	ids := make([]int64, 0, len(hits))
	for _, hit := range hits {
		ids = append(ids, hit.ChatID)
	}
	details, err := c.loadChats(ctx, companyID, ids)
	if err != nil {
		return domain.ToolResult{}, err
	}

	views := make([]messageHitView, 0, len(hits))
	contacts := make([]*domain.Contact, 0, len(details))
	for _, hit := range hits {
		d, ok := details[hit.ChatID]
		if !ok {
			continue
		}
		if d.Contact == nil && hit.ContactName != "" {
			d.Contact = &domain.Contact{Name: hit.ContactName}
		}
		contacts = append(contacts, d.Contact)
		view := messageHitView{
			ChatID:      hit.ChatID,
			ContactName: contactName(d.Contact),
			Status:      d.Status,
			SentAt:      formatTime(hit.SentAt),
		}
		view.Snippet, view.SnippetTruncated = clipSnippet(hit.Snippet)
		views = append(views, view)
	}
	content, kept, err := fitItems(views, c.deps.MaxContentChars, func(items []messageHitView, cut bool) any {
		return struct {
			Messages  []messageHitView  `json:"messages"`
			ModeUsed  domain.SearchMode `json:"mode_used"`
			Degraded  bool              `json:"degraded"`
			Truncated bool              `json:"truncated"`
		}{items, result.ModeUsed, result.Degraded, cut}
	})
	if err != nil {
		return domain.ToolResult{}, err
	}

	chats := make([]domain.ToolChat, 0, len(details))
	for _, view := range views[:kept] {
		// Причина — самое релевантное сообщение чата: выдача уже отсортирована.
		if !slices.ContainsFunc(chats, func(chat domain.ToolChat) bool { return chat.ID == view.ChatID }) {
			chats = append(chats, newToolChat(details[view.ChatID], snippetReason(view.Snippet)))
		}
	}
	return domain.ToolResult{
		Content: content, Chats: chats, SensitiveValues: sensitiveValues(content, contacts), Degraded: result.Degraded,
	}, nil
}

func snippetReason(snippet string) string {
	snippet = clip(snippet, maxReasonRunes-utf8.RuneCountInString("Сообщение: «»"))
	if snippet == "" {
		return "Найдено сообщение"
	}
	return "Сообщение: «" + snippet + "»"
}
