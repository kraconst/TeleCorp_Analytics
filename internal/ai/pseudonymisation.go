package ai

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	concealedValue = "[скрыто]"
	// Bound the input before collecting regular-expression matches.
	maxPseudonymisationInputBytes = 2 << 20
	// Bound the aggregate text scanned for exact repeats.
	maxPseudonymisationScan = 64 << 20

	emailAtom        = `[\p{L}\p{M}\p{N}!#$%&'*+/=?^_{}\x60|~\-]+`
	emailDomainLabel = `[\p{L}\p{N}](?:[\p{L}\p{M}\p{N}-]*[\p{L}\p{M}\p{N}])?`
	labelSpace       = `[\p{Zs}\t\r\n\v\f\x{0085}\x{2028}\x{2029}]`
	labelSeparator   = `(?:` + labelSpace + `*[:—-]` + labelSpace + `*|` + labelSpace + `+)`
	properName       = `[\p{Lu}][\p{L}\p{M}’'-]*(?:[\p{Zs}\t]+[\p{Lu}][\p{L}\p{M}’'-]*){0,2}`

	contractMarker    = `(?:` + labelSpace + `|[№#:\p{Pd}])`
	contractSeparator = `(?:` + contractMarker + `*(?i:номер))?` + contractMarker + `+`
	compactKind       = `(?:PERSON|LOCATION|ORG|LEGAL|CONTRACT|EMAIL|PHONE|TELEGRAM|VALUE)`
	legalForm         = `(?i:ООО|АО|ПАО|ЗАО|ОАО|ИП|АНО|НКО|НАО|ГУП|МУП|ФГУП|ТСЖ|СНТ|ЧОУ|ГБУ|ФГБУ|ФГБОУ ВО)`
	orgLabel          = `(?i:(?:компан|организац|ассоциац|администрац|академ)и(?:я|и|ю|ей)|(?:фонд|университет|институт|союз|банк|центр|департамент|комитет)(?:а|у|ом|е)?|колледж(?:а|у|ем|е)?|(?:лице|музе)(?:й|я|ю|ем|е)|(?:школ|фирм|клиник)(?:а|ы|е|у|ой)|(?:министерств|ведомств|агентств)(?:о|а|у|ом|е))`
	quotedName        = labelSpace + `*[:—]?` + labelSpace + `*[«„"“]([^»“”"\r\n]+)[»“”"]`
	orgBoundary       = `(?:^|[^\p{L}\p{M}\p{N}_])`
)

var (
	errPseudonymisationLimit = errors.New("ai: pseudonymisation input exceeds the processing limit")
	// Accept legacy markers on input as well, but never issue them.
	pseudonymToken = regexp.MustCompile(`\[` + compactKind + `_[A-Z]{12}_[1-9][0-9]*\]|⟦PS_(?:[A-Z]{1,16}_)?[A-P]{24}_[0-9]{6,}⟧`)
	// Models sometimes drop a letter, change brackets or truncate a marker.
	// This wider matcher is for redaction only. Only an exact dictionary key
	// can restore a value. Without the reserved brackets require a long nonce
	// and a counter so ordinary identifiers such as PS_VERSION survive.
	pseudonymCandidate = regexp.MustCompile(`(?i)(?:` +
		`(?:\[{1,2}|⟦|【)[ \t]*` + compactKind + `[ \t]*_(?:[a-z0-9 \t….-]{0,24}_[ \t]*)?[0-9]+[ \t]*(?:⟧|】|\]{1,2})|` +
		`\[[a-z]{1,16}_[a-z]{12}_[0-9]+\]|` +
		`\[` + compactKind + `_[a-z0-9]{8,16}(?:_[0-9]*)?\]?|` +
		`\b` + compactKind + `_[a-z]{8,16}_[0-9]+(?:\]|⟧|】|\b)|` +
		`⟦[ \t]*PS[ \t]*_[a-z0-9_ \t….-]{0,80}(?:⟧|】|\]{1,2})|` +
		`(?:(?:【|\[{1,2})[ \t]*|\b)PS_(?:[a-z]{1,16}_)?[a-z]{16,40}_[0-9]{4,}(?:⟧|】|\]{1,2}|\b)|` +
		`⟦PS_[a-z0-9_]*` +
		`)`)
	emailValue    = regexp.MustCompile(`(?:"(?:[^"\\\r\n]|\\[^\r\n])*"|` + emailAtom + `(?:\.` + emailAtom + `)*)@(?:` + emailDomainLabel + `\.)+` + emailDomainLabel)
	telegramValue = regexp.MustCompile(`(?i)(?:@|(?:https?://)?(?:www\.)?(?:t\.me|telegram\.me)/)[a-z0-9_]{4,}`)

	personValue = regexp.MustCompile(`(?i:меня зовут|контакт(?:ное лицо)?|имя(?: клиента| менеджера)?|ФИО)` + labelSeparator + `(` + properName + `)`)
	// Enforce the boundary during matching. Discarding an earlier match
	// afterwards would let the suffix «ано» in «Подписано ООО ...» consume ООО.
	quotedLegalValue   = regexp.MustCompile(orgBoundary + `(` + legalForm + `)` + quotedName)
	plainLegalValue    = regexp.MustCompile(orgBoundary + `(` + legalForm + `)` + labelSeparator + `(` + properName + `)`)
	quotedCompanyValue = regexp.MustCompile(orgBoundary + `(` + orgLabel + `)` + quotedName)
	plainCompanyValue  = regexp.MustCompile(orgBoundary + `(` + orgLabel + `)` + labelSeparator + `(` + properName + `)`)
	orgPrefix          = regexp.MustCompile(`^(?:(?i:некоммерческ(?:ая|ой|ую))[\p{Zs}\t]+)?` + orgLabel + labelSeparator)
	legalPrefix        = regexp.MustCompile(`^` + legalForm + `(?:` + labelSeparator + `|[«„"“]|$)`)
	orgBeforeMarker    = regexp.MustCompile(orgBoundary + `(` + orgLabel + `)[\p{Zs}\t]+([«„“"]?)$`)
	legalBeforeMarker  = regexp.MustCompile(`(?:^|[^\p{L}\p{M}\p{N}_])((?:(?:` + legalForm + `|(?i:компани(?:я|и|ю|ей)))[\p{Zs}\t]+)+)$`)
	contractValue      = regexp.MustCompile(`(?i:договор(?:а|у|ом|е)?|контракт(?:а|у|ом|е)?|contract)` + contractSeparator + `([\p{L}\p{N}]+(?:[./_\p{Pd}]+[\p{L}\p{N}]+)*)`)
)

type textSpan struct {
	start, end int
}

// pseudonymiser lives only for one provider call. It never escapes in the request or result.
type pseudonymiser struct {
	embedding            bool
	recognizer           Recognizer
	kinds                map[string]string
	prefix               string
	byValue              map[string]string
	originals            map[string]string
	neutralOrganizations map[string]bool
}

func (p *pseudonymiser) kind(value string) string {
	if kind := p.kinds[value]; kind != "" {
		return kind
	}
	// Partially overlapping detections may form a union with no single type.
	return "VALUE"
}

func newPseudonymiser() (*pseudonymiser, error) {
	// Letters only: the nonce cannot be mistaken for a phone number.
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	var prefix [12]byte
	limit := big.NewInt(int64(len(alphabet)))
	for i := range prefix {
		n, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return nil, err
		}
		prefix[i] = alphabet[n.Int64()]
	}

	return &pseudonymiser{
		prefix: string(prefix[:]), byValue: make(map[string]string), originals: make(map[string]string),
	}, nil
}

func (p *pseudonymiser) token(value string) string {
	token, ok := p.byValue[value]
	if !ok {
		token = fmt.Sprintf("[%s_%s_%d]", p.kind(value), p.prefix, len(p.byValue)+1)
		p.byValue[value] = token
		p.originals[token] = value
	}
	return token
}

// mask discovers labelled values before scanning for their exact standalone repeats in all fields.
// Masking happens before line folding, because the phone rules distinguish line breaks from spaces.
func (p *pseudonymiser) mask(ctx context.Context, texts []string, fallbackEnds ...int) (int, error) {
	totalBytes := 0
	for i, text := range texts {
		if len(text) > maxPseudonymisationInputBytes-totalBytes {
			return 0, errPseudonymisationLimit
		}
		totalBytes += len(text)
		texts[i] = pseudonymToken.ReplaceAllString(text, concealedValue)
	}
	entities, err := recognizeFields(ctx, p.recognizer, texts, true)
	if err != nil {
		return 0, err
	}
	return p.maskFieldPrefix(ctx, texts, entities, func(text string, spans []textSpan) string {
		return flattenLines.Replace(p.maskSpans(text, spans))
	}, fallbackEnds...)
}

// Assistant and embedding requests fail immediately on recognition errors.
func recognizeEntities(ctx context.Context, r Recognizer, texts []string) ([][]Entity, error) {
	return recognizeFields(ctx, r, texts, false)
}

// Only summary generation can pass sanitized Slovnet errors to the retry policy.
// Other recognizers may include private request details in their errors.
func recognizeFields(ctx context.Context, r Recognizer, texts []string, forSummary bool) ([][]Entity, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r == nil || len(texts) == 0 {
		return make([][]Entity, len(texts)), nil
	}
	entities, err := r.Recognize(ctx, texts)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if _, trusted := r.(*Slovnet); forSummary && trusted && err != nil {
		return nil, err
	}
	if err != nil || len(entities) != len(texts) {
		return nil, errNER
	}
	return entities, nil
}

// Optional catalogues may be omitted from the payload but still identify
// sensitive values repeated without labels in the transcript. Discover once,
// then scan only the longest permitted prefix for repeats.
func (p *pseudonymiser) maskFieldPrefix(ctx context.Context, texts []string, entities [][]Entity, replace func(string, []textSpan) string, fallbackEnds ...int) (int, error) {
	totalBytes := 0
	for _, text := range texts {
		totalBytes += len(text)
	}

	spans := make([][]textSpan, len(texts))
	end := len(texts)
	for i, text := range texts {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		spans[i] = p.detect(text, entities[i])
		// Division avoids overflowing for an unusually large input.
		for totalBytes != 0 && len(p.kinds) > maxPseudonymisationScan/totalBytes {
			if len(fallbackEnds) == 0 {
				return 0, errPseudonymisationLimit
			}
			next := fallbackEnds[0]
			fallbackEnds = fallbackEnds[1:]
			for _, omitted := range texts[next:end] {
				totalBytes -= len(omitted)
			}
			end = next
		}
	}

	for i, text := range texts[:end] {
		for value := range p.kinds {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			spans[i] = appendLiteralSpans(spans[i], text, value)
		}
		texts[i] = replace(text, spans[i])
	}
	return end, nil
}

func (p *pseudonymiser) detect(text string, entities []Entity) []textSpan {
	if p.kinds == nil {
		p.kinds = make(map[string]string)
	}
	spans := phoneSpans(text)
	for _, span := range spans {
		p.kinds[text[span.start:span.end]] = "PHONE"
	}
	for _, rule := range []struct {
		pattern *regexp.Regexp
		kind    string
	}{
		{emailValue, "EMAIL"}, {telegramValue, "TELEGRAM"},
		{personValue, "PERSON"}, {quotedLegalValue, "LEGAL"}, {plainLegalValue, "LEGAL"},
		{quotedCompanyValue, "ORG"},
		{plainCompanyValue, "ORG"}, {contractValue, "CONTRACT"},
	} {
		for _, pos := range rule.pattern.FindAllStringSubmatchIndex(text, -1) {
			if (rule.pattern == personValue || rule.pattern == contractValue) && pos[0] != 0 {
				preceding, _ := utf8.DecodeLastRuneInString(text[:pos[0]])
				if wordRune(preceding) {
					continue
				}
			}
			span := textSpan{pos[len(pos)-2], pos[len(pos)-1]}
			value := text[span.start:span.end]
			if rule.pattern == contractValue && !strings.ContainsFunc(value, unicode.IsDigit) {
				continue
			}
			kind := rule.kind
			if rule.pattern == plainCompanyValue && legalPrefix.MatchString(value) {
				continue // «компания ООО ...» doesn't make ООО a standalone name.
			}
			if kind == "ORG" && !p.embedding && strings.HasPrefix(strings.ToLower(text[pos[2]:pos[3]]), "организаци") {
				if p.neutralOrganizations == nil {
					p.neutralOrganizations = make(map[string]bool)
				}
				p.neutralOrganizations[value] = true
			}
			if kind == "LEGAL" {
				// Remember the name alone too, even in an earlier field or later turn.
				if !p.embedding {
					p.kinds[text[pos[2]:pos[1]]] = "LEGAL"
					spans = append(spans, textSpan{pos[2], pos[1]})
				}
				kind = "ORG"
			}
			p.kinds[value] = kind
			spans = append(spans, span)
		}
	}
	for _, entity := range entities {
		if entity.Kind == "ORG" && !p.embedding {
			// NER may include a generic noun and one or both quotes. Leave
			// only this known context outside the protected name.
			value := text[entity.Start:entity.End]
			prefix := orgPrefix.FindString(value)
			name := value[len(prefix):]
			if legal := legalPrefix.FindString(name); legal != "" {
				entity.Kind = "LEGAL"
				bare := strings.Trim(name[len(legal):], "«»„“”\"")
				if bare != "" {
					p.kinds[bare] = "ORG"
					start := entity.Start + len(prefix) + len(legal) + strings.Index(name[len(legal):], bare)
					spans = append(spans, textSpan{start, start + len(bare)})
				}
			} else {
				before, _ := utf8.DecodeLastRuneInString(text[:entity.Start+len(prefix)])
				first, _ := utf8.DecodeRuneInString(name)
				if strings.ContainsRune("«„“\"", first) || strings.ContainsRune("«„“\"", before) {
					name = strings.Trim(name, "«»„“”\"")
				}
			}
			if name != "" {
				entity.Start += len(prefix) + strings.Index(value[len(prefix):], name)
				entity.End = entity.Start + len(name)
			}
		}
		value := text[entity.Start:entity.End]
		if p.kinds[value] == "" {
			p.kinds[value] = entity.Kind
		}
		spans = append(spans, textSpan{entity.Start, entity.End})
	}
	return spans
}

func appendLiteralSpans(spans []textSpan, text, value string) []textSpan {
	first, _ := utf8.DecodeRuneInString(value)
	last, _ := utf8.DecodeLastRuneInString(value)
	for offset := 0; offset <= len(text)-len(value); {
		pos := strings.Index(text[offset:], value)
		if pos < 0 {
			break
		}
		start := offset + pos
		end := start + len(value)
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if !(wordRune(first) && wordRune(before)) && !(wordRune(last) && wordRune(after)) {
			spans = append(spans, textSpan{start, end})
		}
		_, size := utf8.DecodeRuneInString(text[start:])
		offset = start + size
	}
	return spans
}

func wordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsNumber(r) || r == '_'
}

func (p *pseudonymiser) maskSpans(text string, spans []textSpan) string {
	return replaceSensitiveSpans(text, spans, p.token)
}

func replaceSensitiveSpans(text string, spans []textSpan, replacement func(string) string) string {
	if len(spans) == 0 {
		return text
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	var out strings.Builder
	last := 0
	for i := 0; i < len(spans); {
		span := spans[i]
		i++
		for i < len(spans) && spans[i].start < span.end {
			span.end = max(span.end, spans[i].end)
			i++
		}
		out.WriteString(text[last:span.start])
		out.WriteString(replacement(text[span.start:span.end]))
		last = span.end
	}
	out.WriteString(text[last:])
	return out.String()
}

func truncatePseudonymisedText(text string, maxChars int) string {
	prefix := truncateRunes(text, maxChars)
	for _, match := range pseudonymToken.FindAllStringIndex(text, -1) {
		if match[0] >= len(prefix) {
			break
		}
		if match[1] > len(prefix) {
			return text[:match[0]]
		}
	}
	return prefix
}

// onlySent discards dictionary entries whose tokens never made it into the final prompt.
func (p *pseudonymiser) onlySent(prompt string) {
	sent := make(map[string]string)
	for _, token := range pseudonymToken.FindAllString(prompt, -1) {
		if original, ok := p.originals[token]; ok {
			sent[token] = original
		}
	}
	p.byValue = nil
	p.kinds = nil
	p.originals = sent
}

// Both nouns share their case endings. Preserve the ending and capitalization.
func neutralOrgLabel(label string) string {
	if !strings.HasPrefix(strings.ToLower(label), "компани") {
		return label
	}
	stem := "организаци"
	if label == strings.ToUpper(label) {
		stem = "ОРГАНИЗАЦИ"
	} else if strings.HasPrefix(label, "К") {
		stem = "Организаци"
	}
	return stem + label[len("компани"):]
}

// Format only known markers in prose, before substituting any sensitive values.
// Tool arguments and standalone names must round-trip verbatim.
func (p *pseudonymiser) formatOrganizations(text string) string {
	if !strings.Contains(text, "[ORG_") && !strings.Contains(text, "[LEGAL_") {
		return text
	}
	var out strings.Builder
	last := 0
	for _, span := range pseudonymCandidate.FindAllStringIndex(text, -1) {
		token := text[span[0]:span[1]]
		value, known := p.originals[token]
		if !known {
			continue
		}
		start := max(last, span[0]-128)
		before := text[start:span[0]]
		switch {
		case strings.HasPrefix(token, "[ORG_"):
			match := orgBeforeMarker.FindStringSubmatchIndex(before)
			if match == nil {
				continue
			}
			label := before[match[2]:match[3]]
			if p.neutralOrganizations[value] {
				label = neutralOrgLabel(label)
			}
			out.WriteString(text[last : start+match[2]])
			out.WriteString(label)
			out.WriteString(before[match[3]:])
			if match[4] != match[5] || strings.HasPrefix(value, "«") || strings.HasPrefix(value, "\"") {
				out.WriteString(token)
			} else {
				out.WriteString("«" + token + "»")
			}
		case strings.HasPrefix(token, "[LEGAL_"):
			end := span[1]
			open, left := utf8.DecodeLastRuneInString(before)
			close, right := utf8.DecodeRuneInString(text[end:])
			if (open == '«' && close == '»') || (open == '"' && close == '"') || (open == '„' && close == '“') || (open == '“' && close == '”') {
				before = before[:len(before)-left]
				end += right
			}
			stop := start + len(before)
			match := legalBeforeMarker.FindStringSubmatchIndex(before)
			if match != nil {
				stop = start + match[2]
			}
			out.WriteString(text[last:stop])
			out.WriteString(token)
			last = end
			continue
		default:
			continue
		}
		last = span[1]
	}
	if last == 0 {
		return text
	}
	out.WriteString(text[last:])
	return out.String()
}

func (p *pseudonymiser) restore(text string) string {
	return p.replaceMarkers(text, func(token string) string {
		if original, ok := p.originals[token]; ok {
			return original
		}
		return concealedValue
	})
}

func (p *pseudonymiser) replaceMarkers(text string, replace func(string) string) string {
	return pseudonymCandidate.ReplaceAllStringFunc(text, func(token string) string {
		// A marker cut inside its nonce cannot be distinguished from an
		// ordinary label such as [PHONE_EXTENSION] without the session prefix.
		if strings.HasPrefix(token, "[") && !strings.ContainsAny(token, "0123456789") &&
			(len(p.prefix) < 8 || !strings.Contains(strings.ToUpper(token), p.prefix[:8])) {
			return token
		}
		return replace(token)
	})
}
