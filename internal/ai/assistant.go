package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
)

const (
	// maxReplyToolCalls ограничивает число вызовов инструментов в одном ответе модели.
	maxReplyToolCalls = 16
	// maxToolNameBytes — предел длины имени функции в OpenAI-совместимом протоколе.
	maxToolNameBytes = 64
	// minNamePartRunes — минимальная длина слова имени, которое скрывается отдельно от всего имени.
	minNamePartRunes = 3
)

var (
	invalidToolNameChar = regexp.MustCompile(`[^A-Za-z0-9_-]`)

	// timestampValue — дата ГГГГ-ММ-ДД или дата со временем в формате RFC3339. Доли секунды вместе
	// со смещением ("00.123456789+03:00") правило Q8 иначе приняло бы за телефон.
	timestampValue = regexp.MustCompile(`\b(?:19|20)[0-9]{2}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12][0-9]|3[01])` +
		`(?:[Tt][0-9]{2}:[0-9]{2}(?::[0-9]{2}(?:\.[0-9]{1,9})?)?(?:[Zz]|[+-][0-9]{2}:[0-9]{2})?)?\b`)

	// technicalKeys и technicalValues вместе задают служебные значения JSON, которые не маскируются,
	// даже если совпали с именем или username контакта. Нужны оба условия: значение вне перечисления
	// под служебным ключом и слово из перечисления под другим ключом маскируются как обычно.
	technicalKeys = stringSet("status", "chat_status", "priority", "type", "risk", "direction",
		"media_type", "mode", "mode_used", "resolved")
	technicalValues = stringSet(
		string(domain.ChatStatusNewLead), string(domain.ChatStatusNegotiation), string(domain.ChatStatusWaitingReply),
		string(domain.ChatStatusInterested), string(domain.ChatStatusUnhappy), string(domain.ChatStatusLost),
		string(domain.ChatStatusActionRequired),
		string(domain.ChatPriorityLow), string(domain.ChatPriorityNormal), string(domain.ChatPriorityHigh),
		string(domain.AlertTypeNoReply), string(domain.AlertTypeComplaint), string(domain.AlertTypeRefusal),
		string(domain.AlertTypeNegative), string(domain.AlertTypeUrgent),
		string(domain.AlertResolvedFalse), string(domain.AlertResolvedTrue), string(domain.AlertResolvedAll),
		string(domain.RiskLow), string(domain.RiskMedium), string(domain.RiskHigh),
		string(domain.MessageDirectionIn), string(domain.MessageDirectionOut),
		string(domain.MediaTypePhoto), string(domain.MediaTypeDocument), string(domain.MediaTypeVoice),
		string(domain.SearchModeAuto), string(domain.SearchModeHybrid), string(domain.SearchModeFulltext),
		string(domain.SearchModeVector), string(domain.SearchModePostgres),
	)
)

func stringSet(values ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		set[value] = struct{}{}
	}
	return set
}

// AssistantSession — диалог ассистента с внешней LLM в пределах одного HTTP-запроса. Один словарь
// псевдонимизации (RFC 13) действует на все шаги: одно значение всегда получает одну метку.
// Словарь живёт только в памяти сессии. Методы нельзя вызывать одновременно из разных горутин;
// разные сессии одного Client независимы.
type AssistantSession struct {
	client     *Client
	pseudonyms *pseudonymiser
	// words — чувствительные значения из одного слова: они ищутся проходом по словам текста.
	// phrases — остальные: их поиск ограничен maxPseudonymisationScan.
	words   map[string]struct{}
	phrases map[string]struct{}
	// replies сопоставляет восстановленный текст модели с исходным, где стоят метки. Без него
	// "[PERSON_…]у" после восстановления ("Ивану") не совпало бы с известным именем на следующем шаге.
	replies map[string]string
	// generatedIDs — счётчик идентификаторов, выданных вызовам без собственного id.
	generatedIDs int
}

// NewAssistantSession создаёт сессию с новым словарём псевдонимизации.
func (c *Client) NewAssistantSession() (*AssistantSession, error) {
	pseudonyms, err := newPseudonymiser()
	if err != nil {
		return nil, fmt.Errorf("%w: ai: cannot prepare protected request", domain.ErrUnavailable)
	}
	return &AssistantSession{
		client:     c,
		pseudonyms: pseudonyms,
		words:      make(map[string]struct{}),
		phrases:    make(map[string]struct{}),
		replies:    make(map[string]string),
	}, nil
}

// RegisterSensitive добавляет известные имена и username, которые скрываются во всех следующих
// запросах сессии. Значение ищется с учётом регистра и границ слов: целиком и по отдельным словам
// с буквами не короче minNamePartRunes. Пустые и односимвольные значения отбрасываются.
func (s *AssistantSession) RegisterSensitive(values []string) {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if utf8.RuneCountInString(value) < 2 {
			continue
		}
		s.remember(value)
		for _, word := range strings.FieldsFunc(value, func(r rune) bool { return !wordRune(r) }) {
			if utf8.RuneCountInString(word) >= minNamePartRunes && strings.ContainsFunc(word, unicode.IsLetter) {
				s.remember(word)
			}
		}
	}
}

func (s *AssistantSession) remember(value string) {
	if strings.ContainsFunc(value, func(r rune) bool { return !wordRune(r) }) {
		s.phrases[value] = struct{}{}
	} else {
		s.words[value] = struct{}{}
	}
}

type assistantRequest struct {
	Model       string             `json:"model"`
	Messages    []assistantMessage `json:"messages"`
	Temperature float64            `json:"temperature"`
	Tools       []assistantTool    `json:"tools,omitempty"`
	ToolChoice  string             `json:"tool_choice,omitempty"`
}

type assistantMessage struct {
	Role       string              `json:"role"`
	Content    *string             `json:"content"` // null только у assistant с tool_calls
	ToolCalls  []assistantToolCall `json:"tool_calls,omitempty"`
	ToolCallID string              `json:"tool_call_id,omitempty"`
}

type assistantToolCall struct {
	ID       string                `json:"id"`
	Type     string                `json:"type"`
	Function assistantFunctionCall `json:"function"`
}

type assistantFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type assistantTool struct {
	Type     string            `json:"type"`
	Function assistantFunction `json:"function"`
}

type assistantFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type assistantResponse struct {
	Choices []struct {
		Message struct {
			Content   *string             `json:"content"`
			ToolCalls []assistantToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
}

// ChatWithTools делает один запрос к модели. messages — полная последовательность сообщений без
// масок: сессия каждый раз маскирует её заново и не меняет входные данные. Тексты роли system
// уходят как есть и не должны содержать данных клиентов. Ответы модели нужно возвращать в messages
// дословно. Content и Arguments результата уже восстановлены. При пустом tools запрос уходит без
// tools и tool_choice.
//
// Ошибки:
//   - пустой messages, неизвестная роль, вызовы инструментов не у assistant и tool без ToolCallID →
//     domain.ErrValidation, сетевого вызова нет;
//   - таймаут клиента или дедлайн ctx → domain.ErrUnavailable и context.DeadlineExceeded;
//   - отмена ctx → domain.ErrUnavailable и context.Canceled;
//   - превышен лимит псевдонимизации → domain.ErrUnavailable, сетевого вызова нет;
//   - остальные ошибки провайдера — как у AnalyzeChat; ответ без текста и вызовов, вызов без имени
//     и больше maxReplyToolCalls вызовов → domain.ErrBadGateway.
func (s *AssistantSession) ChatWithTools(ctx context.Context, messages []domain.AssistantMessage, tools []domain.ToolSpec) (domain.AssistantReply, error) {
	if err := validateAssistantMessages(messages); err != nil {
		return domain.AssistantReply{}, err
	}
	masked, err := s.maskMessages(ctx, messages)
	if err != nil {
		if errors.Is(err, errPseudonymisationLimit) {
			return domain.AssistantReply{}, fmt.Errorf("%w: %w", domain.ErrUnavailable, err)
		}
		if errors.Is(err, domain.ErrUnavailable) {
			return domain.AssistantReply{}, withInterruptCause(err)
		}
		return domain.AssistantReply{}, withInterruptCause(classifyTransportError(ctx, err))
	}

	var instructions string
	for token := range s.pseudonyms.originals {
		if strings.HasPrefix(token, "[ORG_") || strings.HasPrefix(token, "[LEGAL_") {
			instructions = organizationInstructions
			break
		}
	}
	if _, ok := s.client.recognizer.(inflector); ok {
		instructions += assistantCasesInstruction
	}
	if instructions != "" {
		if masked[0].Role == string(domain.AssistantRoleSystem) {
			*masked[0].Content += instructions
		} else {
			masked = append([]assistantMessage{{Role: string(domain.AssistantRoleSystem), Content: &instructions}}, masked...)
		}
	}
	request := assistantRequest{Model: s.client.model, Messages: masked, Temperature: requestTemperature}
	for _, tool := range tools {
		request.ToolChoice = "auto"
		request.Tools = append(request.Tools, assistantTool{Type: "function", Function: assistantFunction{
			Name: tool.Name, Description: tool.Description, Parameters: tool.InputSchema,
		}})
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return domain.AssistantReply{}, fmt.Errorf("ai: encode request: %w", err)
	}
	body, err := s.client.postCompletion(ctx, payload)
	if err != nil {
		return domain.AssistantReply{}, withInterruptCause(err)
	}
	return s.parseReply(ctx, body)
}

func validateAssistantMessages(messages []domain.AssistantMessage) error {
	if len(messages) == 0 {
		return fmt.Errorf("%w: ai: no assistant messages", domain.ErrValidation)
	}
	for _, message := range messages {
		switch message.Role {
		case domain.AssistantRoleSystem, domain.AssistantRoleUser, domain.AssistantRoleAssistant:
		case domain.AssistantRoleTool:
			if message.ToolCallID == "" {
				return fmt.Errorf("%w: ai: tool message has no tool call id", domain.ErrValidation)
			}
		default:
			return fmt.Errorf("%w: ai: unsupported assistant message role", domain.ErrValidation)
		}
		if len(message.ToolCalls) != 0 && message.Role != domain.AssistantRoleAssistant {
			return fmt.Errorf("%w: ai: only assistant messages can contain tool calls", domain.ErrValidation)
		}
	}
	return nil
}

// withInterruptCause добавляет к таймауту или отмене причину, видимую через errors.Is.
func withInterruptCause(err error) error {
	var interrupted *interruptedError
	if errors.As(err, &interrupted) {
		return fmt.Errorf("%w: %w", err, interrupted.cause)
	}
	return err
}
