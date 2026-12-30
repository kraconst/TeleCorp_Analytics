package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kraconst/GO_server/internal/domain"
)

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
