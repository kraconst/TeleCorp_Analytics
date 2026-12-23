package readtools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

// Пределы длины отдельных текстов результата в символах.
const (
	maxNameRunes    = 100
	maxSnippetRunes = domain.SearchSnippetRunes
	maxSummaryRunes = 600
	maxMessageRunes = 1000
	maxReasonRunes  = 160
	maxChatTags     = 10

	unnamedContact = "Контакт без имени"
)

// chatView — общие поля чата в Content.
type chatView struct {
	ChatID             int64               `json:"chat_id"`
	ContactName        string              `json:"contact_name"`
	ContactUsername    string              `json:"contact_username,omitempty"`
	Status             domain.ChatStatus   `json:"status"`
	Priority           domain.ChatPriority `json:"priority"`
	Tags               []string            `json:"tags"`
	UnreadCount        int                 `json:"unread_count"`
	LastMessageAt      string              `json:"last_message_at"`
	AwaitingReplySince string              `json:"awaiting_reply_since,omitempty"`
}

func newChatView(d *usecase.ChatDetails) chatView {
	view := chatView{
		ChatID:        d.ID,
		ContactName:   contactName(d.Contact),
		Status:        d.Status,
		Priority:      d.Priority,
		Tags:          make([]string, 0, min(len(d.Tags), maxChatTags)),
		UnreadCount:   d.UnreadCount,
		LastMessageAt: formatTime(d.LastMessageAt),
	}
	if d.Contact != nil {
		view.ContactUsername = clip(d.Contact.Username, maxNameRunes)
	}
	for _, tag := range d.Tags[:min(len(d.Tags), maxChatTags)] {
		view.Tags = append(view.Tags, tag.Slug)
	}
	if d.AwaitingReplySince != nil {
		view.AwaitingReplySince = formatTime(*d.AwaitingReplySince)
	}
	return view
}

func newToolChat(d *usecase.ChatDetails, reason string) domain.ToolChat {
	return domain.ToolChat{
		ID:          d.ID,
		ContactName: contactName(d.Contact),
		Status:      d.Status,
		Reason:      clip(reason, maxReasonRunes),
	}
}

func contactName(contact *domain.Contact) string {
	if contact != nil {
		if name := clip(contact.Name, maxNameRunes); name != "" {
			return name
		}
		if username := clip(contact.Username, maxNameRunes); username != "" {
			return "@" + strings.TrimPrefix(username, "@")
		}
	}
	return unnamedContact
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

// clip приводит текст к одной строке и обрезает его до limit символов, отмечая
// обрезку многоточием. Переводы строк заменяются пробелами, чтобы в JSON перед
// словом не появлялась буква из \n: она мешает искать имена по границам слов.
func clip(text string, limit int) string {
	clipped, _ := clipText(text, limit)
	return clipped
}

// clipText делает то же, что clip, и сообщает, обрезан ли текст.
//
// Имена, телефоны и адреса скрываются от внешней LLM уже после обрезки, а начало
// номера или фамилии адаптер не распознаёт. Поэтому обрезка отступает к границе,
// которая не разрезает такое значение. Если до неё ничего нет, текст пустой.
func clipText(text string, limit int) (string, bool) {
	return clipRunes(text, limit, false)
}

// clipSnippet обрезает сниппет поиска. Search уже отрезал его по символам, поэтому
// у сниппета предельной длины конец считается разрезанным.
func clipSnippet(snippet string) (string, bool) {
	return clipRunes(snippet, maxSnippetRunes, utf8.RuneCountInString(snippet) >= domain.SearchSnippetRunes)
}

// clipRunes — общая часть clipText и clipSnippet; openEnd означает, что у text
// было неизвестное продолжение.
func clipRunes(text string, limit int, openEnd bool) (string, bool) {
	text = strings.ToValidUTF8(text, "\uFFFD")
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	runes := []rune(text)
	if len(runes) <= limit && !openEnd {
		return text, false
	}
	end := wordBoundary(runes, min(len(runes), limit-1))
	// Отступ к началу слова может разрезать предыдущий номер, если между номерами нет
	// пробела («…45 67/8 912…»), поэтому граница проверяется заново после каждого
	// сдвига. Она движется только влево и не проходит одни и те же цепочки повторно.
	for {
		start, ok := splitDigits(runes, end, openEnd)
		if !ok {
			break
		}
		end = wordBoundary(runes, start)
	}
	clipped := string(runes[:end])
	// Название компании в кавычках адаптер находит только вместе с закрывающей кавычкой.
	if pos := openCompanyName.FindStringSubmatchIndex(clipped); pos != nil &&
		(openEnd || strings.ContainsAny(string(runes[end:]), "»“”\"")) {
		clipped = clipped[:pos[2]]
	}
	clipped = strings.TrimRight(clipped, " ")
	if clipped == "" {
		return "", true
	}
	return clipped + "…", true
}

// wordBoundary возвращает ближайшую к end границу слова слева. Слова разделены
// пробелами, поэтому email, username и ссылка — одно слово.
func wordBoundary(runes []rune, end int) int {
	if end < len(runes) && runes[end] == ' ' {
		return end
	}
	for end > 0 && runes[end-1] != ' ' {
		end--
	}
	return end
}

// splitDigits проверяет, разрезает ли end цепочку цифр с разделителями, и
// возвращает её первую цифру.
func splitDigits(runes []rune, end int, openEnd bool) (int, bool) {
	next := end
	for next < len(runes) && phoneSeparator(runes[next]) {
		next++
	}
	if next == len(runes) && !openEnd || next < len(runes) && !unicode.IsDigit(runes[next]) {
		return 0, false
	}
	first := end
	for i := end - 1; i >= 0; i-- {
		if unicode.IsDigit(runes[i]) {
			first = i
		} else if !phoneSeparator(runes[i]) {
			break
		}
	}
	return first, first < end
}

// phoneSeparator — разделители внутри телефона: те же, что q8Separators в
// internal/ai, и точка. Переводы строк и табуляция к этому моменту уже пробелы.
func phoneSeparator(r rune) bool {
	switch r {
	case '+', '(', ')', '.', '\uFF0B', '\uFF08', '\uFF09', '\u2212',
		'\u200B', '\u200C', '\u200D', '\u2060', '\uFEFF', '\u00AD':
		return true
	}
	return unicode.In(r, unicode.Zs, unicode.Pd)
}

// openCompanyName находит в конце текста название компании без закрывающей
// кавычки. Формы и кавычки — как в quotedCompanyValue в internal/ai.
var openCompanyName = regexp.MustCompile(`(?i:ООО|ПАО|АО|ЗАО|ИП|компания|организация) ?[:—]? ?([«„"“][^»“”"]*)$`)

// encodeContent кодирует результат и сообщает, помещается ли он в limit символов.
func encodeContent(v any, limit int) (json.RawMessage, bool, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	// Без HTML-экранирования имена в Content совпадают с SensitiveValues.
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, false, fmt.Errorf("encode tool result: %w", err)
	}
	content := bytes.TrimSpace(buf.Bytes())
	return content, utf8.RuneCount(content) <= limit, nil
}

// fitItems кодирует наибольшее начало списка, которое помещается в limit, и
// возвращает, сколько элементов вошло.
func fitItems[T any](items []T, limit int, build func(items []T, cut bool) any) (json.RawMessage, int, error) {
	for n := len(items); n >= 0; n-- {
		content, fits, err := encodeContent(build(items[:n], n < len(items)), limit)
		if err != nil {
			return nil, 0, err
		}
		if fits {
			return content, n, nil
		}
	}
	return nil, 0, errContentLimit
}

var errContentLimit = errors.New("tool result does not fit the content limit")

// sensitiveValues возвращает имена и username контактов, которые встречаются в
// content: в исходном виде, в нормализованном clip и в виде JSON-строки.
func sensitiveValues(content json.RawMessage, contacts []*domain.Contact) []string {
	values := make([]string, 0, len(contacts))
	add := func(value string) {
		if value != "" && !slices.Contains(values, value) {
			values = append(values, value)
		}
	}
	for _, contact := range contacts {
		if contact == nil {
			continue
		}
		for _, value := range []string{strings.TrimSpace(contact.Name), strings.TrimSpace(contact.Username)} {
			for _, form := range []string{value, clip(value, maxNameRunes)} {
				escaped := jsonEscaped(form)
				if form == "" || !bytes.Contains(content, []byte(escaped)) {
					continue
				}
				add(form)
				add(escaped)
			}
		}
	}
	return values
}

var jsonEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// jsonEscaped экранирует строку так же, как encodeContent после clip.
func jsonEscaped(s string) string {
	return jsonEscaper.Replace(s)
}
