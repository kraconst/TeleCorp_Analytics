package readtools

import (
	"context"
	"encoding/json"

	"github.com/kraconst/GO_server/internal/domain"
)

type summaryView struct {
	Topic         string           `json:"topic"`
	Agreements    string           `json:"agreements"`
	NextStep      string           `json:"next_step"`
	OpenQuestions string           `json:"open_questions"`
	Risk          domain.RiskLevel `json:"risk"`
	GeneratedAt   string           `json:"generated_at"`
}

type messageView struct {
	Direction     domain.MessageDirection `json:"direction"`
	SentAt        string                  `json:"sent_at"`
	Text          string                  `json:"text"`
	TextTruncated bool                    `json:"text_truncated,omitempty"`
	MediaType     string                  `json:"media_type,omitempty"`
}

type chatDetailsView struct {
	Chat     chatView      `json:"chat"`
	Summary  *summaryView  `json:"summary"`
	Messages []messageView `json:"messages"`
	// Truncated — часть сообщений или саммари не поместилась; обрезка отдельного
	// сообщения отмечается в нём самом.
	Truncated bool `json:"truncated"`
}

func (c *Catalog) chatDetails(ctx context.Context, companyID int64, raw json.RawMessage) (domain.ToolResult, error) {
	var args struct {
		ChatID        int64 `json:"chat_id"`
		MessagesLimit *int  `json:"messages_limit"`
	}
	in := chatDetailsInput
	if err := in.decode(raw, &args); err != nil {
		return domain.ToolResult{}, err
	}
	if args.ChatID <= 0 {
		return domain.ToolResult{}, invalid("argument \"chat_id\" must be positive")
	}
	limit, err := in.intArg("messages_limit", args.MessagesLimit)
	if err != nil {
		return domain.ToolResult{}, err
	}

	// Саммари уже входит в GetDetails. Сообщения читаются последними: их чтение
	// заново проверяет доступ к чату.
	details, err := c.loadChat(ctx, companyID, args.ChatID)
	if err != nil {
		return domain.ToolResult{}, err
	}
	messages, err := c.deps.Messages.ListRecentByChat(ctx, companyID, args.ChatID, limit)
	if err != nil {
		return domain.ToolResult{}, err
	}

	view := chatDetailsView{Chat: newChatView(details), Messages: make([]messageView, 0, len(messages))}
	if s := details.Summary; s != nil {
		text := func(value string) string {
			clipped, cut := clipText(value, maxSummaryRunes)
			view.Truncated = view.Truncated || cut
			return clipped
		}
		view.Summary = &summaryView{
			Topic:         text(s.Topic),
			Agreements:    text(s.Agreements),
			NextStep:      text(s.NextStep),
			OpenQuestions: text(s.OpenQuestions),
			Risk:          s.Risk,
			GeneratedAt:   formatTime(s.GeneratedAt),
		}
	}
	for _, msg := range messages {
		item := messageView{Direction: msg.Direction, SentAt: formatTime(msg.SentAt)}
		item.Text, item.TextTruncated = clipText(msg.Text, maxMessageRunes)
		if msg.MediaType != nil {
			item.MediaType = string(*msg.MediaType)
		}
		view.Messages = append(view.Messages, item)
	}
	content, err := fitChatDetails(view, c.deps.MaxContentChars)
	if err != nil {
		return domain.ToolResult{}, err
	}
	return domain.ToolResult{
		Content:         content,
		Chats:           []domain.ToolChat{newToolChat(details, "Открыт ассистентом")},
		SensitiveValues: sensitiveValues(content, []*domain.Contact{details.Contact}),
	}, nil
}

// fitChatDetails убирает старые сообщения, пока результат не поместится.
// Последнее сообщение важнее саммари, поэтому убирается после него.
func fitChatDetails(view chatDetailsView, limit int) (json.RawMessage, error) {
	for {
		content, fits, err := encodeContent(view, limit)
		if err != nil {
			return nil, err
		}
		if fits {
			return content, nil
		}
		view.Truncated = true
		switch {
		case len(view.Messages) > 1:
			view.Messages = view.Messages[1:]
		case view.Summary != nil:
			view.Summary = nil
		case len(view.Messages) == 1:
			view.Messages = view.Messages[1:]
		default:
			return nil, errContentLimit
		}
	}
}
