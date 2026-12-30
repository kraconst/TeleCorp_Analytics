package usecase

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"reflect"
	"slices"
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

// summaryJob — задача фоновой генерации саммари.
type summaryJob struct {
	companyID int64
	chatID    int64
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

// Generate строит и сохраняет AI-саммари чата компании (RFC 02, порядок Generate / Q5).
// Повторов нет; при актуальном кэше (и !force) возвращается сохранённое саммари без вызова LLM.
func (u *ChatSummaryUsecase) Generate(ctx context.Context, companyID, chatID int64, force bool) (*domain.ChatSummary, error) {
	// 1. Валидация ID.
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if chatID <= 0 {
		return nil, fmt.Errorf("%w: invalid chat_id", domain.ErrValidation)
	}

	// 2. Чат и компания. Без репозиториев проверку пропускать нельзя — это ошибка конфигурации (500).
	if isNilDependency(u.summaries) {
		return nil, errors.New("chat summary repository is not configured")
	}
	chat, err := chatForCompany(ctx, u.chats, u.accounts, companyID, chatID)
	if err != nil {
		return nil, err
	}
	if err := requireWorkingChat(ctx, u.chats, companyID, chatID); err != nil {
		return nil, err
	}

	// 3. AI отключён — всегда 503, даже при актуальном кэше (Q5).
	if !u.aiEnabled() {
		return nil, fmt.Errorf("%w: ai summarizer is disabled", domain.ErrUnavailable)
	}

	release, err := u.acquireChatGen(ctx, chatID)
	if err != nil {
		return nil, err
	}
	defer release()

	// 4. Последние сообщения (ASC); последний элемент — «последнее сообщение» для кэша (Q3).
	msgs, err := u.messages.ListLatestByChat(ctx, companyID, chatID, u.maxMessages)
	if err != nil {
		return nil, fmt.Errorf("list latest messages: %w", err)
	}
	if len(msgs) == 0 {
		return nil, fmt.Errorf("%w: chat has no messages", domain.ErrValidation)
	}
	lastMessageID := msgs[len(msgs)-1].ID

	// 5. Кэш по last_message_id. ErrNotFound — саммари ещё нет.
	previous, err := u.getStoredSummary(ctx, companyID, chatID)
	if err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			return nil, fmt.Errorf("get chat summary: %w", err)
		}
		previous = nil
	}
	if err := recheckManagerChatAccess(ctx, u.chats, u.accounts, companyID, chatID); err != nil {
		return nil, err
	}
	if !force && previous != nil && previous.LastMessageID == lastMessageID {
		if err := requireWorkingChat(ctx, u.chats, companyID, chatID); err != nil {
			return nil, err
		}
		return previous, nil
	}

	// 6. AI-анализ. Ошибка возвращается без сохранения.
	// Keep the summary watermark in storage order. Telegram order breaks time
	// ties for the analysis so a backfilled message cannot look like the newest.
	aiMessages := slices.Clone(msgs)
	slices.SortStableFunc(aiMessages, func(a, b domain.Message) int {
		if order := a.SentAt.Compare(b.SentAt); order != 0 {
			return order
		}
		return cmp.Compare(a.TelegramMessageID, b.TelegramMessageID)
	})
	latest := aiMessages[len(aiMessages)-1]
	analyzedMessageID := latest.ID
	rules, err := u.activeRulesForAnalysis(ctx, companyID, chatID)
	if err != nil {
		return nil, err
	}
	tags, err := u.autoTagsForAnalysis(ctx, companyID, chatID)
	if err != nil {
		return nil, err
	}
	if err := requireWorkingChat(ctx, u.chats, companyID, chatID); err != nil {
		return nil, err
	}
	res, err := u.summarizer.AnalyzeChat(ctx, AnalyzeChatInput{
		Messages: aiMessages, Previous: previous, CustomRules: rules, AvailableTags: slices.Clone(tags),
	})
	if accessErr := recheckManagerChatAccess(ctx, u.chats, u.accounts, companyID, chatID); accessErr != nil {
		return nil, accessErr
	}
	if privacyErr := requireWorkingChat(ctx, u.chats, companyID, chatID); privacyErr != nil {
		return nil, privacyErr
	}
	if err != nil {
		return nil, fmt.Errorf("analyze chat: %w", err)
	}
	if res == nil {
		return nil, fmt.Errorf("%w: ai summarizer returned empty result", domain.ErrBadGateway)
	}

	// 7. Повторная валидация Risk без подстановки значения по умолчанию.
	switch res.Risk {
	case domain.RiskLow, domain.RiskMedium, domain.RiskHigh:
	default:
		return nil, fmt.Errorf("%w: ai summarizer returned invalid risk", domain.ErrBadGateway)
	}

	// 8. Сохранение напрямую в репозиторий (u.Upsert подставляет RiskLow и меняет GeneratedAt).
	// generated_at приводится к микросекундной точности timestamptz до записи и возврата.
	summary := domain.ChatSummary{
		ChatID:        chatID,
		Topic:         res.Topic,
		Agreements:    res.Agreements,
		NextStep:      res.NextStep,
		OpenQuestions: res.OpenQuestions,
		Risk:          res.Risk,
		LastMessageID: lastMessageID,
		GeneratedAt:   time.Now().UTC().Truncate(time.Microsecond),
	}
	if err := u.summaries.Upsert(ctx, companyID, summary); err != nil {
		return nil, fmt.Errorf("save chat summary: %w", err)
	}

	// 9. Применение анализа: частичный успех маркируется только в логе (Q11).
	u.applyAutoTagSuggestions(ctx, companyID, chatID, analyzedMessageID, tags, res.SuggestedTagIDs)
	if handler := u.getAnalysisHandler(); handler != nil {
		analysis := *res
		analysis.AnalyzedMessageID = analyzedMessageID
		// An inbound message contradicts a new manager-waiting recommendation.
		if latest.Direction == domain.MessageDirectionIn && analysis.SuggestedStatus != nil && *analysis.SuggestedStatus == domain.ChatStatusWaitingReply {
			analysis.SuggestedStatus = nil
			if analysis.ClientReplyState == ClientReplyNeeded && chat.StatusSource != domain.StatusSourceManual {
				required := domain.ChatStatusActionRequired
				analysis.SuggestedStatus = &required
			}
		}
		analysis.CustomMatches = validatedCustomAlertMatches(res.CustomMatches, rules, aiMessages)
		analysis.SuggestedTagIDs = nil
		if err := handler.HandleAnalysis(ctx, companyID, chatID, analysis); err != nil {
			log.Printf("chat summary: analysis handler failed (summary saved): company_id=%d chat_id=%d err=%v", companyID, chatID, err)
		}
	}

	// 10. БД сохраняет ручные поля даже при параллельном обновлении.
	saved, err := u.getStoredSummary(ctx, companyID, chatID)
	if accessErr := recheckManagerChatAccess(ctx, u.chats, u.accounts, companyID, chatID); accessErr != nil {
		return nil, accessErr
	}
	if privacyErr := requireWorkingChat(ctx, u.chats, companyID, chatID); privacyErr != nil {
		return nil, privacyErr
	}
	if err != nil {
		return nil, fmt.Errorf("read saved chat summary: %w", err)
	}
	return saved, nil
}

func (u *ChatSummaryUsecase) activeRulesForAnalysis(ctx context.Context, companyID, chatID int64) ([]domain.AlertRule, error) {
	if u.rules == nil {
		return nil, nil
	}
	rules, err := u.rules.ListActiveAlertRules(ctx, companyID)
	if accessErr := recheckManagerChatAccess(ctx, u.chats, u.accounts, companyID, chatID); accessErr != nil {
		return nil, accessErr
	}
	if err != nil {
		if errors.Is(err, domain.ErrForbidden) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("load active alert rules: %w", err)
		}
		// Preserve the summary and built-in analysis even if the rules are temporarily unavailable.
		// Do not log repository errors that might contain rule details.
		log.Printf("chat summary: custom alert rules unavailable; proceeding with built-in analysis: company_id=%d chat_id=%d", companyID, chatID)
		return nil, nil
	}
	return slices.DeleteFunc(slices.Clone(rules), func(rule domain.AlertRule) bool {
		return rule.CompanyID != companyID || !rule.IsActive || rule.ID <= 0 || rule.Revision <= 0
	}), nil
}

func validatedCustomAlertMatches(matches []domain.CustomAlertMatch, rules []domain.AlertRule, messages []domain.Message) []domain.CustomAlertMatch {
	if len(matches) == 0 || len(rules) == 0 {
		return nil
	}
	revisions := make(map[int64]int64, len(rules))
	for _, rule := range rules {
		revisions[rule.ID] = rule.Revision
	}
	messageOrder := make(map[int64]int, len(messages))
	for i, message := range messages {
		messageOrder[message.ID] = i + 1
	}

	validated := make([]domain.CustomAlertMatch, 0, len(rules))
	rulePositions := make(map[int64]int, len(rules))
	for _, match := range matches {
		revision := revisions[match.RuleID]
		order := messageOrder[match.MessageID]
		if match.MessageID <= 0 || order == 0 || revision <= 0 {
			continue
		}
		match.RuleRevision = revision
		if previous, exists := rulePositions[match.RuleID]; exists {
			if order > messageOrder[validated[previous].MessageID] {
				validated[previous] = match
			}
			continue
		}
		rulePositions[match.RuleID] = len(validated)
		validated = append(validated, match)
	}
	return validated
}

// Enqueue ставит фоновую генерацию саммари в очередь. Сигнатура совпадает с OnChatUpdated.
// Импорт с сохраняемой очередью ставит задачу в своей транзакции без этого callback.
// В режиме очереди в памяти отправка неблокирующая, повторные вызовы объединяются.
func (u *ChatSummaryUsecase) Enqueue(_ context.Context, companyID, chatID int64) {
	if companyID <= 0 || chatID <= 0 {
		log.Printf("chat summary: enqueue dropped, invalid ids: company_id=%d chat_id=%d", companyID, chatID)
		return
	}
	if !u.aiEnabled() {
		return
	}
	if u.durable != nil {
		ctx, cancel := context.WithTimeout(context.Background(), summaryQueueTimeout)
		defer cancel()
		if err := u.durable.EnqueueSummary(ctx, companyID, chatID); err != nil {
			log.Printf("chat summary: enqueue failed: company_id=%d chat_id=%d err=%v", companyID, chatID, err)
		}
		return
	}

	u.mu.Lock()
	defer u.mu.Unlock()
	if _, ok := u.queued[chatID]; ok {
		return
	}
	select {
	case u.queue <- summaryJob{companyID: companyID, chatID: chatID}:
		u.queued[chatID] = struct{}{}
	default:
		log.Printf("chat summary: queue is full (%d), job dropped: company_id=%d chat_id=%d", summaryQueueSize, companyID, chatID)
	}
}

// QueueLen возвращает число задач, ожидающих обработки в очереди саммари.
// При ошибке чтения возвращает -1.
func (u *ChatSummaryUsecase) QueueLen() int {
	return u.QueueLenContext(context.Background())
}

// QueueLenContext возвращает глубину очереди или -1, если измерение недоступно.
// При отключённом AI сохранённые задания остаются в очереди.
func (u *ChatSummaryUsecase) QueueLenContext(ctx context.Context) int {
	if u == nil {
		return 0
	}
	if u.durable != nil {
		ctx, cancel := context.WithTimeout(ctx, summaryQueueTimeout)
		defer cancel()
		depth, err := u.durable.SummaryQueueDepth(ctx)
		if err != nil {
			log.Printf("chat summary: queue depth unavailable: %v", err)
			return -1
		}
		return depth
	}
	return len(u.queue)
}

// Run запускает один воркер на экземпляр сервиса.
func (u *ChatSummaryUsecase) Run(ctx context.Context) {
	if !u.aiEnabled() || !u.worker.TryLock() {
		return
	}
	defer u.worker.Unlock()
	if u.durable != nil {
		u.runSummaryQueue(ctx)
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-u.queue:
			u.mu.Lock()
			delete(u.queued, job.chatID)
			u.mu.Unlock()
			if ctx.Err() != nil {
				return
			}
			u.processJob(ctx, job)
		}
	}
}

// processJob выполняет генерацию с force=false и ровно одним повтором для retryable-ошибок AI (D6, Q7).
func (u *ChatSummaryUsecase) processJob(ctx context.Context, job summaryJob) {
	_, err := u.Generate(ctx, job.companyID, job.chatID, false)
	if err == nil || errors.Is(err, errConfirmedPersonalChat) {
		return
	}
	if isRetryableAIError(err) {
		timer := time.NewTimer(summaryRetryDelay(err))
		select {
		case <-ctx.Done():
			timer.Stop()
			log.Printf("chat summary: background retry canceled: company_id=%d chat_id=%d err=%v", job.companyID, job.chatID, err)
			return
		case <-timer.C:
		}
		_, err = u.Generate(ctx, job.companyID, job.chatID, false)
		if err == nil || errors.Is(err, errConfirmedPersonalChat) {
			return
		}
	}
	log.Printf("chat summary: background generation failed: company_id=%d chat_id=%d err=%v", job.companyID, job.chatID, err)
}

// isRetryableAIError: повтор только для ошибок, помеченных ErrAIRetryable (2A-13, Q7):
// 429, любой 5xx провайдера и сетевые ошибки; классификацию выполняет AI-адаптер.
// Таймаут и ошибка чтения тела после 2xx (ErrUnavailable без маркера), ErrBadGateway,
// ErrValidation и ErrNotFound не повторяются.
func isRetryableAIError(err error) bool {
	if !errors.Is(err, ErrAIRetryable) {
		return false
	}
	return !errors.Is(err, domain.ErrBadGateway) &&
		!errors.Is(err, domain.ErrValidation) &&
		!errors.Is(err, domain.ErrNotFound)
}

// summaryRetryDelay возвращает Retry-After провайдера, если он есть и не больше 10s, иначе 2s.
func summaryRetryDelay(err error) time.Duration {
	var ra RetryAfterError
	if errors.As(err, &ra) {
		if d := ra.RetryAfter(); d >= 0 && d <= summaryMaxRetryAfter {
			return d
		}
	}
	return summaryRetryBackoff
}
