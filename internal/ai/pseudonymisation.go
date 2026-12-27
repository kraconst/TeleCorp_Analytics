package ai

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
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
)

var (
	errPseudonymisationLimit = errors.New("ai: pseudonymisation input exceeds the processing limit")
	pseudonymToken           = regexp.MustCompile(`⟦PS_[A-P]{24}_[0-9]{6,}⟧`)
	// Models sometimes drop a letter, change brackets or truncate a marker.
	// This wider matcher is for redaction only. Only an exact dictionary key
	// can restore a value. Without the reserved brackets require a long nonce
	// and a counter so ordinary identifiers such as PS_VERSION survive.
	pseudonymCandidate = regexp.MustCompile(`(?i)(?:` +
		`⟦[ \t]*PS[ \t]*_[a-z0-9_ \t….-]{0,80}(?:⟧|】|\]{1,2})|` +
		`(?:(?:【|\[{1,2})[ \t]*|\b)PS_[a-z]{16,40}_[0-9]{4,}(?:⟧|】|\]{1,2}|\b)|` +
		`⟦PS_[a-z0-9_]*` +
		`)`)
	emailValue    = regexp.MustCompile(`(?:"(?:[^"\\\r\n]|\\[^\r\n])*"|` + emailAtom + `(?:\.` + emailAtom + `)*)@(?:` + emailDomainLabel + `\.)+` + emailDomainLabel)
	telegramValue = regexp.MustCompile(`(?i)(?:@|(?:https?://)?(?:www\.)?(?:t\.me|telegram\.me)/)[a-z0-9_]{4,}`)

	personValue        = regexp.MustCompile(`(?i:меня зовут|контакт(?:ное лицо)?|имя(?: клиента| менеджера)?|ФИО)` + labelSeparator + `(` + properName + `)`)
	quotedCompanyValue = regexp.MustCompile(`(?i:ООО|ПАО|АО|ЗАО|ИП|компания|организация)` + labelSpace + `*[:—]?` + labelSpace + `*[«„"“]([^»“”"\r\n]+)[»“”"]`)
	plainCompanyValue  = regexp.MustCompile(`(?i:ООО|ПАО|АО|ЗАО|ИП)` + labelSeparator + `(` + properName + `)`)
	contractValue      = regexp.MustCompile(`(?i:договор(?:а|у|ом|е)?|контракт(?:а|у|ом|е)?|contract)` + contractSeparator + `([\p{L}\p{N}]+(?:[./_\p{Pd}]+[\p{L}\p{N}]+)*)`)
)

type textSpan struct {
	start, end int
}

// pseudonymiser lives only for one provider call. It never escapes in the request or result.
type pseudonymiser struct {
	prefix    string
	byValue   map[string]string
	originals map[string]string
}

func newPseudonymiser() (*pseudonymiser, error) {
	const alphabet = "ABCDEFGHIJKLMNOP"
	var nonce [12]byte
	if _, err := io.ReadFull(rand.Reader, nonce[:]); err != nil {
		return nil, err
	}
	var prefix [len(nonce) * 2]byte
	for i, b := range nonce {
		prefix[i*2] = alphabet[b>>4]
		prefix[i*2+1] = alphabet[b&15]
	}

	return &pseudonymiser{
		prefix: string(prefix[:]), byValue: make(map[string]string), originals: make(map[string]string),
	}, nil
}

func (p *pseudonymiser) token(value string) string {
	token, ok := p.byValue[value]
	if !ok {
		token = fmt.Sprintf("⟦PS_%s_%06d⟧", p.prefix, len(p.byValue)+1)
		p.byValue[value] = token
		p.originals[token] = value
	}
	return token
}

// mask discovers labelled values before scanning for their exact standalone repeats in all fields.
// Masking happens before line folding, because the phone rules distinguish line breaks from spaces.
func (p *pseudonymiser) mask(ctx context.Context, texts []string, fallbackEnds ...int) (int, error) {
	return maskFieldPrefix(ctx, texts, func(text string, spans []textSpan) string {
		return flattenLines.Replace(p.maskSpans(text, spans))
	}, fallbackEnds...)
}

// maskFields shares detected values only within one protection scope.
func maskFields(ctx context.Context, texts []string, replace func(string, []textSpan) string) error {
	_, err := maskFieldPrefix(ctx, texts, replace)
	return err
}

// Optional catalogues may be omitted from the payload but still identify
// sensitive values repeated without labels in the transcript. Discover once,
// then scan only the longest permitted prefix for repeats.
func maskFieldPrefix(ctx context.Context, texts []string, replace func(string, []textSpan) string, fallbackEnds ...int) (int, error) {
	totalBytes := 0
	for _, text := range texts {
		if len(text) > maxPseudonymisationInputBytes-totalBytes {
			return 0, errPseudonymisationLimit
		}
		totalBytes += len(text)
	}

	spans := make([][]textSpan, len(texts))
	known := make(map[string]struct{})
	end := len(texts)
	for i, text := range texts {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		text = pseudonymToken.ReplaceAllString(text, concealedValue)
		texts[i] = text
		spans[i] = detectSensitiveSpans(text)
		for _, span := range spans[i] {
			known[text[span.start:span.end]] = struct{}{}
		}
		// Division avoids overflowing for an unusually large input.
		for totalBytes != 0 && len(known) > maxPseudonymisationScan/totalBytes {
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
		for value := range known {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			spans[i] = appendLiteralSpans(spans[i], text, value)
		}
		texts[i] = replace(text, spans[i])
	}
	return end, nil
}

func detectSensitiveSpans(text string) []textSpan {
	spans := phoneSpans(text)
	for _, pattern := range []*regexp.Regexp{emailValue, telegramValue} {
		for _, pos := range pattern.FindAllStringIndex(text, -1) {
			spans = append(spans, textSpan{pos[0], pos[1]})
		}
	}
	for _, pattern := range []*regexp.Regexp{personValue, quotedCompanyValue, plainCompanyValue, contractValue} {
		for _, pos := range pattern.FindAllStringSubmatchIndex(text, -1) {
			if pos[0] != 0 {
				preceding, _ := utf8.DecodeLastRuneInString(text[:pos[0]])
				if wordRune(preceding) {
					continue
				}
			}
			value := text[pos[2]:pos[3]]
			if pattern == contractValue && !strings.ContainsFunc(value, unicode.IsDigit) {
				continue
			}
			spans = append(spans, textSpan{pos[2], pos[3]})
		}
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
	p.originals = sent
}

func (p *pseudonymiser) restore(text string) string {
	return pseudonymCandidate.ReplaceAllStringFunc(text, func(token string) string {
		if original, ok := p.originals[token]; ok {
			return original
		}
		return concealedValue
	})
}
