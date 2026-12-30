package ai

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
)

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
