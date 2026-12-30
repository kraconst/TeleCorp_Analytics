package usecase

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

const (
	// summaryQueueSize — размер буфера фоновой очереди генерации (Q7).
	summaryQueueSize = 100
	// summaryRetryBackoff — пауза перед единственным повтором без валидного Retry-After (Q7).
	summaryRetryBackoff = 2 * time.Second
	// summaryMaxRetryAfter — максимальный учитываемый Retry-After провайдера (Q7).
	summaryMaxRetryAfter = 10 * time.Second
	// defaultSummaryMaxMessages — лимит сообщений контекста при maxMessages <= 0.
	defaultSummaryMaxMessages = 50
)

// AIAnalysisHandler обрабатывает результаты AI-анализа (автостатусы и алерты) и адаптирует функцию к ChatAnalysisHandler.
type AIAnalysisHandler func(ctx context.Context, companyID, chatID int64, result *AIAnalysisResult) error

func (fn AIAnalysisHandler) HandleAnalysis(ctx context.Context, companyID, chatID int64, res AIAnalysisResult) error {
	if fn == nil {
		return nil
	}
	return fn(ctx, companyID, chatID, &res)
}

type ChatSummaryUsecase struct {
	summaries ChatSummaryRepository
	rules     ActiveAlertRuleRepository
	autoTags  AutoTagRepository
	chats     ChatRepository
	accounts  AccountRepository

	messages    RecentMessageRepository
	summarizer  ChatSummarizer // nil — AI отключён
	analysis    ChatAnalysisHandler
	maxMessages int

	durable    SummaryQueueRepository
	jobTimeout time.Duration
	worker     sync.Mutex
	queue      chan summaryJob
	mu         sync.Mutex
	queued     map[int64]struct{}      // chatID задач, стоящих в очереди
	generating map[int64]chan struct{} // сериализация конкурентных Generate по chatID
}

// NewChatSummaryUsecase создаёт usecase без AI: Generate возвращает ErrUnavailable, Enqueue — no-op.
func NewChatSummaryUsecase(summaries ChatSummaryRepository, chats ChatRepository, accounts AccountRepository) *ChatSummaryUsecase {
	return NewChatSummaryUsecaseWithAI(summaries, chats, accounts, nil, nil, nil, 0)
}

// NewChatSummaryUsecaseWithAI создаёт usecase с AI-генерацией.
// summarizer == nil — AI отключён; analysis == nil — результат анализа не применяется;
// maxMessages <= 0 — используется лимит по умолчанию (50).
func NewChatSummaryUsecaseWithAI(
	summaries ChatSummaryRepository,
	chats ChatRepository,
	accounts AccountRepository,
	messages RecentMessageRepository,
	summarizer ChatSummarizer,
	analysis ChatAnalysisHandler,
	maxMessages int,
) *ChatSummaryUsecase {
	if maxMessages <= 0 {
		maxMessages = defaultSummaryMaxMessages
	}
	// Typed-nil (например, (*ai.Client)(nil)) приводится к литеральному nil,
	// чтобы проверки `== nil` надёжно означали «зависимость отсутствует».
	if isNilDependency(messages) {
		messages = nil
	}
	if isNilDependency(summarizer) {
		summarizer = nil
	}
	if isNilDependency(analysis) {
		analysis = nil
	}
	rules, _ := summaries.(ActiveAlertRuleRepository)
	if isNilDependency(rules) {
		rules = nil
	}
	autoTags, _ := chats.(AutoTagRepository)
	if isNilDependency(autoTags) {
		autoTags = nil
	}
	return &ChatSummaryUsecase{
		summaries:   summaries,
		rules:       rules,
		autoTags:    autoTags,
		chats:       chats,
		accounts:    accounts,
		messages:    messages,
		summarizer:  summarizer,
		analysis:    analysis,
		maxMessages: maxMessages,
		queue:       make(chan summaryJob, summaryQueueSize),
		queued:      make(map[int64]struct{}),
		generating:  make(map[int64]chan struct{}),
	}
}

func (u *ChatSummaryUsecase) acquireChatGen(ctx context.Context, chatID int64) (func(), error) {
	for {
		u.mu.Lock()
		if u.generating == nil {
			u.generating = make(map[int64]chan struct{})
		}
		wait, busy := u.generating[chatID]
		if !busy {
			done := make(chan struct{})
			u.generating[chatID] = done
			u.mu.Unlock()
			return func() {
				u.mu.Lock()
				delete(u.generating, chatID)
				close(done)
				u.mu.Unlock()
			}, nil
		}
		u.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wait:
		}
	}
}

func isNilDependency(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.Interface:
		return rv.IsNil()
	default:
		return false
	}
}

func (u *ChatSummaryUsecase) aiEnabled() bool {
	return u.summarizer != nil && u.messages != nil
}

// SetAnalysisHandler регистрирует обработчик результата AI-анализа.
func (u *ChatSummaryUsecase) SetAnalysisHandler(fn AIAnalysisHandler) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if fn == nil {
		u.analysis = nil
		return
	}
	u.analysis = fn
}

func (u *ChatSummaryUsecase) getAnalysisHandler() ChatAnalysisHandler {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.analysis
}

// ApplyAnalysisResult передаёт результат AI-анализа зарегистрированному обработчику автостатусов и алертов.
func (u *ChatSummaryUsecase) ApplyAnalysisResult(ctx context.Context, companyID, chatID int64, result *AIAnalysisResult) error {
	if companyID <= 0 {
		return fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if chatID <= 0 {
		return fmt.Errorf("%w: invalid chat_id", domain.ErrValidation)
	}
	if result == nil {
		return fmt.Errorf("%w: analysis result is required", domain.ErrValidation)
	}
	handler := u.getAnalysisHandler()
	if handler == nil {
		return requireWorkingChat(ctx, u.chats, companyID, chatID)
	}
	if _, err := chatForCompany(ctx, u.chats, u.accounts, companyID, chatID); err != nil {
		return err
	}
	if err := requireWorkingChat(ctx, u.chats, companyID, chatID); err != nil {
		return err
	}
	return handler.HandleAnalysis(ctx, companyID, chatID, *result)
}

func (u *ChatSummaryUsecase) Upsert(ctx context.Context, companyID int64, summary domain.ChatSummary) error {
	if companyID <= 0 {
		return fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if summary.ChatID <= 0 {
		return fmt.Errorf("%w: invalid chat_id", domain.ErrValidation)
	}
	if summary.LastMessageID < 0 {
		return fmt.Errorf("%w: invalid last_message_id", domain.ErrValidation)
	}
	summary.Topic = strings.TrimSpace(summary.Topic)
	summary.Agreements = strings.TrimSpace(summary.Agreements)
	summary.NextStep = strings.TrimSpace(summary.NextStep)
	summary.OpenQuestions = strings.TrimSpace(summary.OpenQuestions)
	if summary.Risk == "" {
		summary.Risk = domain.RiskLow
	} else {
		switch summary.Risk {
		case domain.RiskLow, domain.RiskMedium, domain.RiskHigh:
		default:
			return fmt.Errorf("%w: invalid risk '%s'", domain.ErrValidation, summary.Risk)
		}
	}
	summary.GeneratedAt = time.Now().UTC()
	summary.ManualEdit = true

	if isNilDependency(u.summaries) {
		return errors.New("chat summary repository is not configured")
	}
	if _, err := chatForCompany(ctx, u.chats, u.accounts, companyID, summary.ChatID); err != nil {
		return err
	}
	if err := requireWorkingChat(ctx, u.chats, companyID, summary.ChatID); err != nil {
		return err
	}
	return u.summaries.Upsert(ctx, companyID, summary)
}

func (u *ChatSummaryUsecase) GetByChatID(ctx context.Context, companyID, chatID int64) (*domain.ChatSummary, error) {
	if _, err := chatForCompany(ctx, u.chats, u.accounts, companyID, chatID); err != nil {
		return nil, err
	}
	if err := requireVisibleChatSummary(ctx, u.chats, companyID, chatID); err != nil {
		return nil, err
	}
	summary, err := u.getStoredSummary(ctx, companyID, chatID)
	if err != nil {
		return nil, err
	}
	if err := recheckManagerChatAccess(ctx, u.chats, u.accounts, companyID, chatID); err != nil {
		return nil, err
	}
	if err := requireVisibleChatSummary(ctx, u.chats, companyID, chatID); err != nil {
		return nil, err
	}
	return summary, nil
}

func (u *ChatSummaryUsecase) getStoredSummary(ctx context.Context, companyID, chatID int64) (*domain.ChatSummary, error) {
	if isNilDependency(u.summaries) {
		return nil, errors.New("chat summary repository is not configured")
	}
	summary, err := u.summaries.GetByChatID(ctx, companyID, chatID)
	if err != nil {
		return nil, err
	}
	if summary == nil {
		return nil, fmt.Errorf("%w: chat summary not found", domain.ErrNotFound)
	}
	// Репозиторий может вернуть момент времени в локальной зоне.
	result := *summary
	result.GeneratedAt = result.GeneratedAt.UTC()
	return &result, nil
}
