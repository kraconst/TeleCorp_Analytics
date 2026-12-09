// Package sim содержит инструменты песочницы для прогона реальной синхронизации
// без живых Telegram-аккаунтов.
package sim

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

// Dialog — заранее сгенерированный диалог аккаунта.
type Dialog struct {
	Meta     usecase.TelegramDialog
	Messages []domain.Message
}

// Client — фейковый usecase.TelegramSyncClient, отдающий заранее переданные
// диалоги и сообщения. Данные разделены по паре (companyID, accountID).
type Client struct {
	mu       sync.RWMutex
	accounts map[clientKey]*clientAccount
}

var _ usecase.TelegramSyncClient = (*Client)(nil)
var _ usecase.TelegramAccountReader = (*accountReader)(nil)

// readerErrClosed возвращается методами reader после возврата колбэка WithAccount.
var readerErrClosed = errors.New("sim: Telegram account reader used after WithAccount returned")

type clientKey struct {
	companyID int64
	accountID int64
}

// clientAccount неизменяем после сохранения в Client: каждое изменение строит
// новое значение, поэтому reader может держать указатель как снимок.
type clientAccount struct {
	dialogs map[int64]clientDialog
}

// clientDialog хранит метаданные в исходном виде; lastGiven показывает, что
// LastMessageAt задан вызывающим, иначе он вычисляется по последнему сообщению.
type clientDialog struct {
	meta      usecase.TelegramDialog
	lastGiven bool
	messages  []domain.Message
}

// NewClient создаёт пустой клиент.
func NewClient() *Client {
	return &Client{accounts: make(map[clientKey]*clientAccount)}
}

// SetAccount заменяет весь набор диалогов аккаунта.
func (c *Client) SetAccount(companyID, accountID int64, dialogs []Dialog) error {
	if err := clientValidateIDs(companyID, accountID); err != nil {
		return err
	}
	account := &clientAccount{dialogs: make(map[int64]clientDialog, len(dialogs))}
	for i, dialog := range dialogs {
		meta := dialog.Meta
		if meta.TelegramUserID <= 0 {
			return fmt.Errorf("%w: dialog %d has non-positive Telegram user ID", domain.ErrValidation, i)
		}
		if _, ok := account.dialogs[meta.TelegramUserID]; ok {
			return fmt.Errorf("%w: duplicate Telegram user ID %d", domain.ErrValidation, meta.TelegramUserID)
		}
		if meta.UnreadCount < 0 {
			return fmt.Errorf("%w: dialog with Telegram user ID %d has negative unread count", domain.ErrValidation, meta.TelegramUserID)
		}
		messages := clientCopyMessages(dialog.Messages)
		if err := clientValidateMessages(messages, 0, nil); err != nil {
			return fmt.Errorf("dialog with Telegram user ID %d: %w", meta.TelegramUserID, err)
		}
		account.dialogs[meta.TelegramUserID] = clientDialog{
			meta:      meta,
			lastGiven: !meta.LastMessageAt.IsZero(),
			messages:  messages,
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.accounts[clientKey{companyID: companyID, accountID: accountID}] = account
	return nil
}

// AppendMessages дописывает новые сообщения в существующий диалог.
func (c *Client) AppendMessages(companyID, accountID, telegramUserID int64, messages []domain.Message) error {
	if err := clientValidateIDs(companyID, accountID); err != nil {
		return err
	}
	if telegramUserID <= 0 {
		return fmt.Errorf("%w: Telegram user ID must be positive", domain.ErrValidation)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	key := clientKey{companyID: companyID, accountID: accountID}
	account, ok := c.accounts[key]
	if !ok {
		return fmt.Errorf("%w: sim account %d of company %d is not registered", domain.ErrNotFound, accountID, companyID)
	}
	dialog, ok := account.dialogs[telegramUserID]
	if !ok {
		return fmt.Errorf("%w: sim dialog with Telegram user ID %d is not registered", domain.ErrNotFound, telegramUserID)
	}
	var lastID int64
	var last *domain.Message
	if n := len(dialog.messages); n > 0 {
		last = &dialog.messages[n-1]
		lastID = last.TelegramMessageID
	}
	added := clientCopyMessages(messages)
	if err := clientValidateMessages(added, lastID, last); err != nil {
		return fmt.Errorf("dialog with Telegram user ID %d: %w", telegramUserID, err)
	}

	merged := make([]domain.Message, 0, len(dialog.messages)+len(added))
	merged = append(merged, dialog.messages...)
	merged = append(merged, added...)
	dialog.messages = merged

	updated := &clientAccount{dialogs: make(map[int64]clientDialog, len(account.dialogs))}
	for id, d := range account.dialogs {
		updated.dialogs[id] = d
	}
	updated.dialogs[telegramUserID] = dialog
	c.accounts[key] = updated
	return nil
}

// WithAccount реализует usecase.TelegramSyncClient.
func (c *Client) WithAccount(ctx context.Context, companyID, accountID int64,
	fn func(context.Context, usecase.TelegramAccountReader) error) error {
	if fn == nil {
		return fmt.Errorf("%w: sync callback is required", domain.ErrValidation)
	}
	if err := clientValidateIDs(companyID, accountID); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	c.mu.RLock()
	account, ok := c.accounts[clientKey{companyID: companyID, accountID: accountID}]
	c.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: sim account %d of company %d is not registered", usecase.ErrTelegramSessionInvalid, accountID, companyID)
	}

	reader := &accountReader{account: account}
	defer reader.closed.Store(true)
	return fn(ctx, reader)
}

// accountReader читает снимок данных аккаунта, сделанный на входе в WithAccount.
type accountReader struct {
	account *clientAccount
	closed  atomic.Bool

	mu     sync.Mutex
	listed map[int64]struct{}
}

func (r *accountReader) ListDialogs(ctx context.Context) ([]usecase.TelegramDialog, error) {
	if r.closed.Load() {
		return nil, readerErrClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	result := make([]usecase.TelegramDialog, 0, len(r.account.dialogs))
	listed := make(map[int64]struct{}, len(r.account.dialogs))
	for id, dialog := range r.account.dialogs {
		meta := dialog.meta
		if !dialog.lastGiven && len(dialog.messages) > 0 {
			meta.LastMessageAt = dialog.messages[len(dialog.messages)-1].SentAt
		}
		result = append(result, meta)
		listed[id] = struct{}{}
	}
	slices.SortFunc(result, func(a, b usecase.TelegramDialog) int {
		if c := b.LastMessageAt.Compare(a.LastMessageAt); c != 0 {
			return c
		}
		switch {
		case a.TelegramUserID < b.TelegramUserID:
			return -1
		case a.TelegramUserID > b.TelegramUserID:
			return 1
		}
		return 0
	})

	r.mu.Lock()
	r.listed = listed
	r.mu.Unlock()
	return result, nil
}

func (r *accountReader) ListHistory(ctx context.Context, dialog usecase.TelegramDialog, afterID int64) ([]domain.Message, error) {
	if r.closed.Load() {
		return nil, readerErrClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if afterID < 0 || afterID > math.MaxInt32 {
		return nil, fmt.Errorf("%w: Telegram history offset exceeds the message ID range", domain.ErrValidation)
	}
	r.mu.Lock()
	_, listed := r.listed[dialog.TelegramUserID]
	r.mu.Unlock()
	if !listed {
		return nil, fmt.Errorf("%w: load Telegram dialogs before requesting history for this user", domain.ErrValidation)
	}

	messages := r.account.dialogs[dialog.TelegramUserID].messages
	start := sort.Search(len(messages), func(i int) bool {
		return messages[i].TelegramMessageID > afterID
	})
	return clientCopyMessages(messages[start:]), nil
}

func clientValidateIDs(companyID, accountID int64) error {
	if companyID <= 0 {
		return fmt.Errorf("%w: company ID must be positive", domain.ErrValidation)
	}
	if accountID <= 0 {
		return fmt.Errorf("%w: account ID must be positive", domain.ErrValidation)
	}
	return nil
}

// clientValidateMessages проверяет сообщения диалога; prev — последнее уже
// сохранённое сообщение (nil для нового диалога), prevID — его ID.
func clientValidateMessages(messages []domain.Message, prevID int64, prev *domain.Message) error {
	for i, msg := range messages {
		if msg.TelegramMessageID < 1 || msg.TelegramMessageID > math.MaxInt32 {
			return fmt.Errorf("%w: message %d has ID %d outside 1..%d", domain.ErrValidation, i, msg.TelegramMessageID, math.MaxInt32)
		}
		if msg.TelegramMessageID <= prevID {
			return fmt.Errorf("%w: message %d has ID %d not greater than previous ID %d", domain.ErrValidation, i, msg.TelegramMessageID, prevID)
		}
		if msg.SentAt.IsZero() {
			return fmt.Errorf("%w: message %d has zero SentAt", domain.ErrValidation, i)
		}
		if prev != nil && !msg.SentAt.After(prev.SentAt) {
			return fmt.Errorf("%w: message %d has SentAt not after the previous message", domain.ErrValidation, i)
		}
		if msg.Direction != domain.MessageDirectionIn && msg.Direction != domain.MessageDirectionOut {
			return fmt.Errorf("%w: message %d has invalid direction %q", domain.ErrValidation, i, msg.Direction)
		}
		prevID = msg.TelegramMessageID
		prev = &messages[i]
	}
	return nil
}

// clientCopyMessages возвращает глубокую копию (не nil) с нулевыми ID и ChatID:
// их назначает storage при импорте.
func clientCopyMessages(messages []domain.Message) []domain.Message {
	result := make([]domain.Message, len(messages))
	for i, msg := range messages {
		if msg.MediaType != nil {
			media := *msg.MediaType
			msg.MediaType = &media
		}
		msg.ID = 0
		msg.ChatID = 0
		result[i] = msg
	}
	return result
}
