package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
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

// maskedPart — текст, который маскируется и записывается в dst.
type maskedPart struct {
	dst       *string
	fragments []fragment
}

// maskMessages переводит сообщения в формат запроса и маскирует их. Сначала значения собираются по
// всем текстам, поэтому найденное в результате инструмента скрывается и в более раннем вопросе.
func (s *AssistantSession) maskMessages(ctx context.Context, messages []domain.AssistantMessage) ([]assistantMessage, error) {
	out := make([]assistantMessage, len(messages))
	parts := make([]maskedPart, 0, len(messages))
	totalBytes := 0
	add := func(dst *string, role domain.AssistantRole, text string, structured bool) error {
		ownTokens := false
		if role == domain.AssistantRoleAssistant {
			if original, ok := s.replies[text]; ok {
				text, ownTokens = original, true
			}
		}
		if len(text) > maxPseudonymisationInputBytes-totalBytes {
			return errPseudonymisationLimit
		}
		totalBytes += len(text)
		part := maskedPart{dst: dst, fragments: splitFragments(text, structured)}
		for i := range part.fragments {
			if f := &part.fragments[i]; !f.fixed {
				f.replace(s.concealTokens(f.text, ownTokens))
			}
		}
		parts = append(parts, part)
		return nil
	}

	for i, message := range messages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		content := message.Content
		out[i] = assistantMessage{Role: string(message.Role), Content: &content}
		if message.Role == domain.AssistantRoleSystem {
			continue
		}
		if message.Role == domain.AssistantRoleTool {
			out[i].ToolCallID = message.ToolCallID
		}
		if err := add(&content, message.Role, content, message.Role == domain.AssistantRoleTool); err != nil {
			return nil, err
		}
		if len(message.ToolCalls) == 0 {
			continue
		}
		if content == "" {
			out[i].Content = nil
		}
		out[i].ToolCalls = make([]assistantToolCall, len(message.ToolCalls))
		for j, call := range message.ToolCalls {
			out[i].ToolCalls[j] = assistantToolCall{
				ID: call.ID, Type: "function", Function: assistantFunctionCall{Name: call.Name},
			}
			if err := add(&out[i].ToolCalls[j].Function.Arguments, message.Role, call.Arguments, true); err != nil {
				return nil, err
			}
		}
	}

	if err := s.maskParts(ctx, parts, totalBytes); err != nil {
		return nil, err
	}
	return out, nil
}

// recognizeParts отправляет в NER только декодированные значения. Нельзя распознавать
// внутри меток из прошлых ответов модели или склеивать сущности по разные стороны метки.
func (s *AssistantSession) recognizeParts(ctx context.Context, parts []maskedPart) error {
	if s.client.recognizer == nil {
		return nil
	}
	type segment struct {
		dst    *fragment
		offset int
	}
	var segments []segment
	var texts []string
	add := func(f *fragment, start, end int) {
		if strings.TrimSpace(f.text[start:end]) != "" {
			segments = append(segments, segment{f, start})
			texts = append(texts, f.text[start:end])
		}
	}
	for _, part := range parts {
		for i := range part.fragments {
			f := &part.fragments[i]
			if f.fixed {
				continue
			}
			start := 0
			for _, pos := range pseudonymToken.FindAllStringIndex(f.text, -1) {
				add(f, start, pos[0])
				start = pos[1]
			}
			add(f, start, len(f.text))
		}
	}
	if len(texts) == 0 {
		return nil
	}
	entities, err := recognizeEntities(ctx, s.client.recognizer, texts)
	if err != nil {
		return err
	}
	for i, seg := range segments {
		for _, entity := range entities[i] {
			entity.Start += seg.offset
			entity.End += seg.offset
			seg.dst.entities = append(seg.dst.entities, entity)
		}
	}
	return nil
}

func (s *AssistantSession) maskParts(ctx context.Context, parts []maskedPart, totalBytes int) error {
	overLimit := func() bool { return totalBytes != 0 && len(s.phrases) > maxPseudonymisationScan/totalBytes }
	if overLimit() {
		return errPseudonymisationLimit
	}
	if err := s.recognizeParts(ctx, parts); err != nil {
		return err
	}
	for _, part := range parts {
		for i := range part.fragments {
			f := &part.fragments[i]
			if f.fixed {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if overLimit() {
				return errPseudonymisationLimit
			}
			f.timestamps = timestampValue.FindAllStringIndex(f.text, -1)
			// Явно подписанный номер договора в виде даты начинается вместе с ней и остаётся скрытым,
			// а ложный "телефон" из долей секунды лежит внутри метки времени.
			f.spans = slices.DeleteFunc(s.pseudonyms.detect(f.text, f.entities), func(span textSpan) bool {
				return f.insideTimestamp(span, 1)
			})
			for _, span := range f.spans {
				s.remember(f.text[span.start:span.end])
			}
		}
	}
	if overLimit() {
		return errPseudonymisationLimit
	}

	for _, part := range parts {
		var masked strings.Builder
		for i := range part.fragments {
			f := &part.fragments[i]
			if !f.fixed {
				if err := ctx.Err(); err != nil {
					return err
				}
				known := s.appendWordSpans(nil, f.text)
				for phrase := range s.phrases {
					known = appendLiteralSpans(known, f.text, phrase)
				}
				known = slices.DeleteFunc(known, func(span textSpan) bool { return f.insideTimestamp(span, 0) })
				f.replace(s.pseudonyms.maskSpans(f.text, append(f.spans, known...)))
			}
			masked.WriteString(f.raw)
		}
		*part.dst = masked.String()
	}
	return nil
}

// appendWordSpans находит известные значения из одного слова за один проход. Правило границ то же,
// что в appendLiteralSpans: совпасть должна вся непрерывная последовательность wordRune.
func (s *AssistantSession) appendWordSpans(spans []textSpan, text string) []textSpan {
	start := -1
	addWord := func(end int) {
		if start < 0 {
			return
		}
		if _, ok := s.words[text[start:end]]; ok {
			spans = append(spans, textSpan{start, end})
		}
		start = -1
	}
	for i, r := range text {
		if !wordRune(r) {
			addWord(i)
		} else if start < 0 {
			start = i
		}
	}
	addWord(len(text))
	return spans
}

// concealTokens убирает чужие метки. Метки этой сессии сохраняются только в исходных ответах
// модели (own): в тексте пользователя или инструмента метка не может быть настоящей.
func (s *AssistantSession) concealTokens(text string, own bool) string {
	// В сохранённом ответе модели может быть исходный испорченный маркер.
	return s.pseudonyms.replaceMarkers(text, func(token string) string {
		if _, ok := s.pseudonyms.originals[token]; own && ok {
			return token
		}
		return concealedValue
	})
}

func (s *AssistantSession) parseReply(ctx context.Context, body []byte) (domain.AssistantReply, error) {
	var resp assistantResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return domain.AssistantReply{}, fmt.Errorf("%w: ai response is not a valid chat completion", domain.ErrBadGateway)
	}
	if len(resp.Choices) == 0 {
		return domain.AssistantReply{}, fmt.Errorf("%w: ai response has no choices", domain.ErrBadGateway)
	}
	message := resp.Choices[0].Message
	if len(message.ToolCalls) > maxReplyToolCalls {
		return domain.AssistantReply{}, fmt.Errorf("%w: ai response has more than %d tool calls", domain.ErrBadGateway, maxReplyToolCalls)
	}

	var reply domain.AssistantReply
	if message.Content != nil && strings.TrimSpace(*message.Content) != "" {
		if _, ok := s.client.recognizer.(inflector); ok && len(message.ToolCalls) == 0 {
			text, codes, err := parseAssistantAnswer(*message.Content)
			if err != nil {
				return domain.AssistantReply{}, err
			}
			reply.Content = s.pseudonyms.restoreFields(ctx, s.client.recognizer, []string{text}, [][]string{codes})[0]
			if reply.Content != text {
				// В историю можно вернуть только маскированный текст без служебной обёртки.
				s.replies[reply.Content] = text
			}
		} else {
			reply.Content = s.restoreReply(*message.Content, false)
		}
	}
	ids := make(map[string]struct{}, len(message.ToolCalls))
	for _, call := range message.ToolCalls {
		name := invalidToolNameChar.ReplaceAllString(strings.TrimSpace(call.Function.Name), "_")
		if name == "" {
			return domain.AssistantReply{}, fmt.Errorf("%w: ai response tool call has no function name", domain.ErrBadGateway)
		}
		// Результат связывается с вызовом по id, поэтому пустой или повторный id заменяется своим.
		id := call.ID
		for _, used := ids[id]; used || id == ""; _, used = ids[id] {
			s.generatedIDs++
			id = fmt.Sprintf("call_auto_%d", s.generatedIDs)
		}
		ids[id] = struct{}{}
		reply.ToolCalls = append(reply.ToolCalls, domain.ToolCall{
			ID:        id,
			Name:      name[:min(len(name), maxToolNameBytes)],
			Arguments: s.restoreReply(call.Function.Arguments, true),
		})
	}
	if reply.Content == "" && len(reply.ToolCalls) == 0 {
		return domain.AssistantReply{}, fmt.Errorf("%w: ai response has neither content nor tool calls", domain.ErrBadGateway)
	}
	return reply, nil
}

func parseAssistantAnswer(content string) (string, []string, error) {
	text := stripCodeFence(content)
	if tail, ok := strings.CutPrefix(text, "["); ok {
		// Reject truncated arrays rather than leaking their JSON wrapper, but
		// keep a plain answer starting with an unquoted pseudonym intact.
		tail = strings.TrimSpace(tail)
		if strings.HasPrefix(tail, `"`) || strings.HasPrefix(tail, "{") || json.Valid([]byte(text)) {
			return parseAnswerParts(json.RawMessage(text))
		}
	}
	if !strings.HasPrefix(text, "{") {
		return content, nil, nil // Провайдер ответил обычным текстом.
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &obj) != nil {
		return "", nil, fmt.Errorf("%w: invalid assistant answer", domain.ErrBadGateway)
	}
	if raw := obj["answer"]; len(raw) > 0 && raw[0] == '[' {
		return parseAnswerParts(raw)
	}
	answer, err := requiredString(obj, "answer")
	if err != nil || answer == "" {
		return "", nil, fmt.Errorf("%w: missing assistant answer", domain.ErrBadGateway)
	}
	return answer, parseCases(answer, obj["cases"]), nil
}

// parseAnswerParts keeps case metadata attached to its own occurrence. Offsets
// are in the masked answer, never in the text restored for the user.
func parseAnswerParts(raw json.RawMessage) (string, []string, error) {
	invalid := fmt.Errorf("%w: invalid assistant answer parts", domain.ErrBadGateway)
	var parts []json.RawMessage
	if json.Unmarshal(raw, &parts) != nil {
		return "", nil, invalid
	}
	var joined strings.Builder
	ends := make([]int, 0, len(parts))
	byOffset := make(map[int]string)
	for _, part := range parts {
		if part[0] == '"' {
			var prose string
			if json.Unmarshal(part, &prose) != nil {
				return "", nil, invalid
			}
			joined.WriteString(prose)
		} else {
			var entry struct {
				Marker string          `json:"marker"`
				Case   json.RawMessage `json:"case"`
			}
			if json.Unmarshal(part, &entry) != nil || entry.Marker == "" {
				return "", nil, invalid
			}
			if pseudonymToken.FindString(entry.Marker) != entry.Marker {
				joined.WriteString(concealedValue)
			} else {
				var code string
				if json.Unmarshal(entry.Case, &code) == nil && validCaseCode(code) {
					byOffset[joined.Len()] = code
				}
				joined.WriteString(entry.Marker)
			}
		}
		ends = append(ends, joined.Len())
	}
	text := joined.String()
	if strings.TrimSpace(text) == "" {
		return "", nil, invalid
	}
	// A token split across parts must not become a dictionary key when joined.
	// Bare tokens in prose get an empty case and cannot shift later forms.
	var safe strings.Builder
	var codes []string
	last := 0
	for _, span := range pseudonymCandidate.FindAllStringIndex(text, -1) {
		for ends[0] <= span[0] {
			ends = ends[1:]
		}
		if span[1] > ends[0] {
			safe.WriteString(text[last:span[0]])
			safe.WriteString(concealedValue)
			last = span[1]
		} else if inflectedKind(text[span[0]:span[1]]) != "" {
			codes = append(codes, byOffset[span[0]])
		}
	}
	safe.WriteString(text[last:])
	return safe.String(), codes, nil
}

// restoreReply восстанавливает метки в тексте модели и запоминает его исходный вид.
func (s *AssistantSession) restoreReply(text string, structured bool) string {
	var out strings.Builder
	for _, f := range splitFragments(text, structured) {
		if !f.fixed {
			value := f.text
			if !structured {
				value = s.pseudonyms.formatOrganizations(value)
			}
			f.replace(s.pseudonyms.restore(value))
		}
		out.WriteString(f.raw)
	}
	restored := out.String()
	if restored != text {
		s.replies[restored] = text
	}
	return restored
}

// fragment — часть текста сообщения. raw попадает в результат, text — то же значение без
// JSON-экранирования. У fixed-частей (структура, ключи, числа, служебные значения) есть только raw.
type fragment struct {
	raw        string
	text       string
	fixed      bool
	quoted     bool
	timestamps [][]int
	spans      []textSpan
	entities   []Entity
}

// replace меняет значение. Неизменённая строка сохраняет исходную запись в JSON.
func (f *fragment) replace(text string) {
	if text == f.text {
		return
	}
	f.text, f.raw = text, text
	if f.quoted {
		f.raw = quoteJSON(text)
	}
}

// insideTimestamp сообщает, что span целиком лежит внутри даты и начинается не раньше чем через
// offset байт от её начала.
func (f *fragment) insideTimestamp(span textSpan, offset int) bool {
	return slices.ContainsFunc(f.timestamps, func(pos []int) bool {
		return span.start >= pos[0]+offset && span.end <= pos[1]
	})
}

// splitFragments делит JSON на строковые значения и неизменяемые части между ними. Обычный текст,
// невалидный JSON и отдельное число (им может быть телефон) возвращаются одной изменяемой частью.
func splitFragments(text string, structured bool) []fragment {
	whole := []fragment{{raw: text, text: text}}
	start := strings.TrimLeft(text, " \t\r\n")
	if !structured || start == "" || !strings.Contains(`{["`, start[:1]) || !json.Valid([]byte(text)) {
		return whole
	}

	var out []fragment
	key, last, afterColon := "", 0, false
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case ' ', '\t', '\r', '\n':
		case ':':
			afterColon = true
		case '"':
			end := i + 1
			for text[end] != '"' {
				if text[end] == '\\' {
					end++
				}
				end++
			}
			end++
			var value string
			if err := json.Unmarshal([]byte(text[i:end]), &value); err != nil {
				return whole
			}
			if strings.HasPrefix(strings.TrimLeft(text[end:], " \t\r\n"), ":") {
				key = value
			} else if !afterColon || !technicalValue(key, value) {
				out = append(out,
					fragment{raw: text[last:i], fixed: true},
					fragment{raw: text[i:end], text: value, quoted: true})
				last = end
			}
			afterColon = false
			i = end - 1
		default:
			afterColon = false
		}
	}
	return append(out, fragment{raw: text[last:], fixed: true})
}

func technicalValue(key, value string) bool {
	_, knownKey := technicalKeys[key]
	_, knownValue := technicalValues[value]
	return knownKey && knownValue
}

// quoteJSON кодирует строку без HTML-экранирования. Кодирование строки не возвращает ошибку.
func quoteJSON(text string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(text); err != nil {
		return `""`
	}
	return strings.TrimSuffix(buf.String(), "\n")
}
