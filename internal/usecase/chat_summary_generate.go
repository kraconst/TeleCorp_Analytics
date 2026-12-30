package usecase

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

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
