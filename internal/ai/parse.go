package ai

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type chatCompletionResponse struct {
	Choices []struct {
		Message struct {
			Content *string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

// parseCompletion разбирает ответ chat completions. Текст ошибок не содержит тело ответа.
func parseCompletion(body []byte, prompt analysisPromptContext) (*usecase.AIAnalysisResult, [][]string, error) {
	var resp chatCompletionResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, nil, fmt.Errorf("%w: ai response is not a valid chat completion", domain.ErrBadGateway)
	}
	if len(resp.Choices) == 0 {
		return nil, nil, fmt.Errorf("%w: ai response has no choices", domain.ErrBadGateway)
	}
	content := resp.Choices[0].Message.Content
	if content == nil || strings.TrimSpace(*content) == "" {
		return nil, nil, fmt.Errorf("%w: ai response content is empty", domain.ErrBadGateway)
	}
	return parseAnalysis(*content, prompt)
}

// parseAnalysis разбирает JSON-анализ модели (Q10, 2A-8, 2A-8a, 2A-9).
// Строго (ErrBadGateway): не JSON-объект, отсутствующие/null/нестроковые topic, agreements,
// next_step, open_questions, risk и недопустимый risk. Значение risk по умолчанию не подставляется.
// Терпимо: suggested_status, alert_types, client_reply_state, matched_rules и suggested_tags.
func parseAnalysis(content string, prompt analysisPromptContext) (*usecase.AIAnalysisResult, [][]string, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stripCodeFence(content)), &obj); err != nil || obj == nil {
		return nil, nil, fmt.Errorf("%w: ai analysis is not a JSON object", domain.ErrBadGateway)
	}

	var res usecase.AIAnalysisResult
	fields := []struct {
		key string
		dst *string
	}{
		{"topic", &res.Topic},
		{"agreements", &res.Agreements},
		{"next_step", &res.NextStep},
		{"open_questions", &res.OpenQuestions},
	}
	var metadata map[string]json.RawMessage
	if err := json.Unmarshal(obj["cases"], &metadata); err != nil {
		metadata = nil // Старый ответ или неверный формат падежей не отменяет анализ.
	}
	cases := make([][]string, len(fields))
	for i, f := range fields {
		v, err := requiredString(obj, f.key)
		if err != nil {
			return nil, nil, err
		}
		*f.dst = v
		cases[i] = parseCases(v, metadata[f.key])
	}

	riskRaw, err := requiredString(obj, "risk")
	if err != nil {
		return nil, nil, err
	}
	risk, ok := normalizeRisk(riskRaw)
	if !ok {
		logValue("rejected", "risk", textLogValue(riskRaw), "unsupported value")
		return nil, nil, fmt.Errorf("%w: ai analysis field \"risk\" has unsupported value", domain.ErrBadGateway)
	}
	res.Risk = risk

	sRaw, sPresent := obj["suggested_status"]
	res.SuggestedStatus = parseSuggestedStatus(sRaw, sPresent)
	aRaw, aPresent := obj["alert_types"]
	res.AlertTypes = parseAlertTypes(aRaw, aPresent)
	res.ClientReplyState = parseClientReplyState(obj["client_reply_state"])
	res.CustomMatches = parseCustomMatches(obj["matched_rules"], prompt)
	res.SuggestedTagIDs = parseSuggestedTags(obj["suggested_tags"], prompt)
	return &res, cases, nil
}

func parseCases(text string, raw json.RawMessage) []string {
	var byKind map[string]json.RawMessage
	if err := json.Unmarshal(raw, &byKind); err != nil || len(byKind) == 0 {
		return nil
	}
	// При ошибке одного типа оставляем его позиции пустыми, не сдвигая второй.
	positions := make(map[string][]int)
	var codes []string
	for _, token := range pseudonymCandidate.FindAllString(text, -1) {
		kind := inflectedKind(token)
		if kind == "" {
			continue
		}
		if len(codes) >= maxInflections {
			return nil
		}
		positions[kind] = append(positions[kind], len(codes))
		codes = append(codes, "")
	}
	haveCodes := false
	for kind, indices := range positions {
		var values []string
		if json.Unmarshal(byKind[kind], &values) != nil || len(values) != len(indices) || !validCaseList(values) {
			continue
		}
		for i, index := range indices {
			codes[index] = values[i]
		}
		haveCodes = true
	}
	if !haveCodes {
		return nil
	}
	return codes
}

func validCaseList(values []string) bool {
	for _, value := range values {
		if !validCaseCode(value) {
			return false
		}
	}
	return true
}

func parseCustomMatches(raw json.RawMessage, prompt analysisPromptContext) []domain.CustomAlertMatch {
	if len(prompt.ruleRevisions) == 0 || len(raw) == 0 {
		return nil
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil
	}
	var matches []domain.CustomAlertMatch
	type matchPosition struct {
		resultIndex  int
		messageIndex int
	}
	positions := make(map[int64]matchPosition)
	for _, entry := range entries {
		var item struct {
			RuleID       int64 `json:"rule_id"`
			MessageIndex int   `json:"message_index"`
		}
		if err := json.Unmarshal(entry, &item); err != nil {
			continue
		}
		revision, allowed := prompt.ruleRevisions[item.RuleID]
		if !allowed || item.MessageIndex <= 0 || item.MessageIndex > len(prompt.messageIDs) {
			continue
		}
		messageID := prompt.messageIDs[item.MessageIndex-1]
		if messageID <= 0 {
			continue
		}
		match := domain.CustomAlertMatch{RuleID: item.RuleID, RuleRevision: revision, MessageID: messageID}
		if position, found := positions[item.RuleID]; found {
			if item.MessageIndex > position.messageIndex {
				positions[item.RuleID] = matchPosition{position.resultIndex, item.MessageIndex}
				matches[position.resultIndex] = match
			}
			continue
		}
		positions[item.RuleID] = matchPosition{len(matches), item.MessageIndex}
		matches = append(matches, match)
	}
	return matches
}

func parseSuggestedTags(raw json.RawMessage, prompt analysisPromptContext) []int64 {
	if len(prompt.tagIDs) == 0 || len(raw) == 0 {
		return nil
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil
	}
	var tags []int64
	seen := make(map[int64]struct{}, len(prompt.tagIDs))
	for _, entry := range entries {
		var item struct {
			TagID        int64 `json:"tag_id"`
			MessageIndex int   `json:"message_index"`
		}
		if err := json.Unmarshal(entry, &item); err != nil {
			continue
		}
		_, offered := prompt.tagIDs[item.TagID]
		_, duplicate := seen[item.TagID]
		if !offered || duplicate || item.MessageIndex <= 0 || item.MessageIndex > len(prompt.messageIDs) ||
			prompt.messageIDs[item.MessageIndex-1] <= 0 {
			continue
		}
		seen[item.TagID] = struct{}{}
		tags = append(tags, item.TagID)
	}
	return tags
}

// Only an explicit valid decision may close the current wait. Older model
// responses and unknown values preserve the conservative fallback.
func parseClientReplyState(raw json.RawMessage) usecase.ClientReplyState {
	var state usecase.ClientReplyState
	if err := json.Unmarshal(raw, &state); err == nil {
		switch state {
		case usecase.ClientReplyClosed, usecase.ClientReplyNeeded:
			return state
		}
	}
	return usecase.ClientReplyUncertain
}

// stripCodeFence снимает обёртку ```json … ``` или ``` … ```.
func stripCodeFence(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") {
		return s
	}
	s = s[len("```"):]
	if nl := strings.IndexByte(s, '\n'); nl >= 0 {
		if tag := strings.TrimSpace(s[:nl]); tag == "" || strings.EqualFold(tag, "json") {
			s = s[nl+1:]
		}
	} else if len(s) >= len("json") && strings.EqualFold(s[:len("json")], "json") {
		s = s[len("json"):]
	}
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}

func requiredString(obj map[string]json.RawMessage, key string) (string, error) {
	raw, ok := obj[key]
	if !ok {
		return "", fmt.Errorf("%w: ai analysis is missing field %q", domain.ErrBadGateway, key)
	}
	if isJSONNull(raw) {
		return "", fmt.Errorf("%w: ai analysis field %q is null", domain.ErrBadGateway, key)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", fmt.Errorf("%w: ai analysis field %q is not a string", domain.ErrBadGateway, key)
	}
	return strings.TrimSpace(s), nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func normalizeEnum(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func normalizeRisk(s string) (domain.RiskLevel, bool) {
	v := domain.RiskLevel(normalizeEnum(s))
	for _, r := range allowedRisks {
		if v == r {
			return r, true
		}
	}
	return "", false
}

// parseSuggestedStatus: отсутствие, null, нестроковый тип или неизвестное значение → nil.
func parseSuggestedStatus(raw json.RawMessage, present bool) *domain.ChatStatus {
	if !present || isJSONNull(raw) {
		return nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		logValue("dropped", "suggested_status", rawLogValue(raw), "not a string")
		return nil
	}
	v := domain.ChatStatus(normalizeEnum(s))
	for _, st := range allowedStatuses {
		if v == st {
			out := st
			return &out
		}
	}
	logValue("dropped", "suggested_status", textLogValue(s), "unknown value")
	return nil
}

// parseAlertTypes: отсутствие, null или значение иной формы, чем массив строк, → пустой список.
// В массиве строк отбрасываются неизвестные значения, no_reply и дубли. Порядок сохраняется.
// Результат всегда non-nil.
func parseAlertTypes(raw json.RawMessage, present bool) []domain.AlertType {
	out := []domain.AlertType{}
	if !present || isJSONNull(raw) {
		return out
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		logValue("dropped", "alert_types", rawLogValue(raw), "not an array")
		return out
	}
	values := make([]string, len(items))
	for i, item := range items {
		if isJSONNull(item) || json.Unmarshal(item, &values[i]) != nil {
			for _, dropped := range items {
				logValue("dropped", "alert_types", rawLogValue(dropped), "array contains a non-string")
			}
			return out
		}
	}
	seen := make(map[domain.AlertType]bool, len(values))
	for _, s := range values {
		v := domain.AlertType(normalizeEnum(s))
		switch {
		case v == domain.AlertTypeNoReply:
			logValue("dropped", "alert_types", string(domain.AlertTypeNoReply), "no_reply is set by the system only")
		case !isAllowedAlertType(v):
			logValue("dropped", "alert_types", textLogValue(s), "unknown value")
		case seen[v]:
			logValue("dropped", "alert_types", string(v), "duplicate")
		default:
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func isAllowedAlertType(v domain.AlertType) bool {
	for _, a := range allowedAlertTypes {
		if v == a {
			return true
		}
	}
	return false
}

// logValue принимает только безопасную метку или значение из проверенного перечисления.
func logValue(action, field, safeValue, reason string) {
	log.Printf("ai: %s %s value %q: %s", action, field, safeValue, reason)
}

// textLogValue классифицирует исходный текст по Q8, не сохраняя его фрагментов.
func textLogValue(value string) string {
	if maskPhones(value) != value {
		return phoneMask
	}
	return "[текст]"
}

// rawLogValue проверяет строки и числа внутри JSON по Q8. Декодер восстанавливает переносы
// и Unicode из escape-последовательностей. Содержимое ключей и значений остаётся вне лога.
func rawLogValue(raw json.RawMessage) string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	for {
		token, err := dec.Token()
		if err != nil {
			// Исходный JSON уже провалидирован перед разбором полей.
			return "[JSON]"
		}
		if number, ok := token.(json.Number); ok {
			token = number.String()
		}
		if value, ok := token.(string); ok && textLogValue(value) == phoneMask {
			return phoneMask
		}
	}
}
