package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxInflections = 128
	maxFormBytes   = 512
)

type inflection struct {
	Text string `json:"text"`
	Kind string `json:"kind"`
	Case string `json:"case"`
}

// Inflection is optional. A recognizer failure must still block model requests.
type inflector interface {
	Inflect(context.Context, []inflection) ([]string, error)
}

const deliveryObject = `(?:документы|документов|посылку|посылки|договора?(?:[ \t]+№?[ \t]*\[CONTRACT_[A-Z]{12}_[1-9][0-9]*\])?)`

var (
	errInflection = errors.New("ai: local inflection failed")
	// Only a named recipient after an explicit inanimate direct object.
	// "Доставить лично Ивана" can mean transporting Ivan himself.
	recipientPrefix = regexp.MustCompile(`(?i)(?:^|[^\pL])(?:(?:передать|доставить|доставка|передача)[ \t]+` + deliveryObject +
		`|` + deliveryObject + `[ \t]+(?:нужно[ \t]+)?(?:передать|доставить))[ \t]+лично[ \t]+\z`)
	aboutPrefix = regexp.MustCompile(`(?:^|[\s\p{Zs}«(—:])([оО][бБ]?)[\t\p{Zs}]+\z`)
	formPattern = regexp.MustCompile(`^[А-Яа-яЁё]+(?:[ -][А-Яа-яЁё]+)*$`)
)

func (item inflection) valid() bool {
	if item.Kind != "PERSON" && item.Kind != "LOCATION" {
		return false
	}
	return validCaseCode(item.Case) && len(item.Text) <= maxFormBytes && formPattern.MatchString(item.Text)
}

func validCaseCode(code string) bool {
	switch code {
	case "NOM", "GEN", "DAT", "ACC", "INS", "PRE":
		return true
	default:
		return false
	}
}

func validForms(items []inflection, forms []string) bool {
	if len(forms) != len(items) {
		return false
	}
	for i, form := range forms {
		if len(form) > maxFormBytes || !formPattern.MatchString(form) ||
			strings.Count(form, " ") != strings.Count(items[i].Text, " ") ||
			strings.Count(form, "-") != strings.Count(items[i].Text, "-") {
			return false
		}
	}
	return true
}

// Inflect reuses the restricted NER client. Never expose request data, response
// bodies or transport diagnostics from this local service to the caller.
func (s *Slovnet) Inflect(ctx context.Context, items []inflection) ([]string, error) {
	if len(items) == 0 || len(items) > maxInflections {
		return nil, errInflection
	}
	for _, item := range items {
		if !item.valid() {
			return nil, errInflection
		}
	}
	body, err := json.Marshal(struct {
		Items []inflection `json:"items"`
	}{items})
	if err != nil {
		return nil, errInflection
	}
	ctx, cancel := context.WithTimeout(ctx, min(s.timeout, 2*time.Second))
	defer cancel()
	endpoint := strings.TrimSuffix(s.endpoint, "/recognize") + "/inflect"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errInflection
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := s.client.Do(req)
	if err != nil {
		return nil, errInflection
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errInflection
	}
	const limit = 256 << 10
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(b) > limit {
		return nil, errInflection
	}
	var payload struct {
		Forms []string `json:"forms"`
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&payload) != nil || d.Decode(new(any)) != io.EOF || !validForms(items, payload.Forms) {
		return nil, errInflection
	}
	return payload.Forms, nil
}

func inflectedKind(token string) string {
	// Count exact occurrences even for foreign markers, but never a valid
	// substring of a damaged marker (e.g. a second pair of brackets).
	if token == "" || pseudonymToken.FindString(token) != token {
		return ""
	}
	switch {
	case strings.HasPrefix(token, "[PERSON_"):
		return "PERSON"
	case strings.HasPrefix(token, "[LOCATION_"):
		return "LOCATION"
	default:
		return ""
	}
}

type formPosition struct {
	offset int
	index  int
}

// Only change the preposition immediately before a successfully inflected
// marker. Examine original prose, never text inserted by another substitution.
func agreeAbout(text string, positions []formPosition, items []inflection, forms []string) string {
	var out strings.Builder
	last := 0
	for _, pos := range positions {
		i := pos.index
		if i < 0 || i >= len(forms) || items[i].Case != "PRE" {
			continue
		}
		start := max(last, pos.offset-64)
		match := aboutPrefix.FindStringSubmatchIndex(text[start:pos.offset])
		if match == nil || (start > last && match[2] == 0) {
			continue
		}
		begin, end := start+match[2], start+match[3]
		prep := text[begin:end]
		first, _ := utf8.DecodeRuneInString(forms[i])
		vowel := strings.ContainsRune("АОИУЭаоиуэ", first)
		if vowel == strings.HasSuffix(strings.ToLower(prep), "б") {
			continue
		}
		out.WriteString(text[last:begin])
		out.WriteString(prep[:len("о")])
		if vowel {
			out.WriteString("б")
		}
		last = end
	}
	if last == 0 {
		return text
	}
	out.WriteString(text[last:])
	return out.String()
}

// restoreFields never trusts a value supplied by the model for inflection.
// Only local dictionary entries are sent, in occurrence order (including repeats).
// A missing or invalid case must not shift later entries, even across fields.
func (p *pseudonymiser) restoreFields(ctx context.Context, r Recognizer, fields []string, cases [][]string) []string {
	client, enabled := r.(inflector)
	var items []inflection
	positions := make([][]formPosition, len(fields))
	if enabled && len(fields) == len(cases) && ctx.Err() == nil {
		for i, text := range fields {
			start := len(items)
			if len(cases[i]) == 0 || start+len(cases[i]) > maxInflections {
				continue
			}
			valid := true
			var indices []formPosition
			index := 0
			for _, span := range pseudonymCandidate.FindAllStringIndex(text, -1) {
				token := text[span[0]:span[1]]
				value, known := p.originals[token]
				kind := inflectedKind(token)
				if kind == "" {
					continue
				}
				if index >= len(cases[i]) {
					valid = false
					break
				}
				code := cases[i][index]
				index++
				// parseCases counts foreign tokens too. Consume their metadata
				// without ever sending them to the local service or restoring them.
				if !known {
					continue
				}
				if kind == "PERSON" && code == "ACC" && recipientPrefix.MatchString(text[max(0, span[0]-256):span[0]]) {
					code = "DAT"
				}
				item := inflection{value, kind, code}
				if !item.valid() {
					// A missing case or unsupported spelling (e.g. initials)
					// only requires verbatim restoration of this occurrence.
					indices = append(indices, formPosition{span[0], -1})
					continue
				}
				indices = append(indices, formPosition{span[0], len(items)})
				items = append(items, item)
			}
			if !valid || index != len(cases[i]) {
				items = items[:start]
				continue
			}
			positions[i] = indices
		}
	}
	var forms []string
	if len(items) != 0 {
		// Inflection runs after the protected request. If it fails, restore
		// the exact original spellings without retrying the external model.
		if result, err := client.Inflect(ctx, items); err == nil && validForms(items, result) {
			forms = result
		}
	}
	out := make([]string, len(fields))
	for i, text := range fields {
		indices := positions[i]
		if len(indices) == 0 || len(forms) == 0 {
			out[i] = p.restore(p.formatOrganizations(text))
			continue
		}
		text = agreeAbout(text, indices, items, forms)
		out[i] = p.replaceMarkers(p.formatOrganizations(text), func(token string) string {
			original, ok := p.originals[token]
			if !ok {
				return concealedValue
			}
			if inflectedKind(token) == "" || len(indices) == 0 {
				return original
			}
			index := indices[0].index
			indices = indices[1:]
			if index < 0 || index >= len(forms) {
				return original
			}
			return forms[index]
		})
	}
	return out
}
