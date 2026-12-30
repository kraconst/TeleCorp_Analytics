package ai

import (
	"context"
	"slices"
	"strings"

	"github.com/kraconst/GO_server/internal/domain"
)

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
