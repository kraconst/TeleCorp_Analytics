package readtools

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

const (
	// maxEchoRunes ограничивает значения модели, повторяемые в тексте ошибки.
	maxEchoRunes = 40
	dateLayout   = "2006-01-02"

	dateFormatHint = "Формат YYYY-MM-DD или RFC3339; учитывается день UTC."
)

// inputSchema — аргументы инструмента: источник и JSON Schema, и проверок.
type inputSchema struct {
	properties map[string]property
	required   []string
}

type property struct {
	Type        string   `json:"type"`
	Description string   `json:"description"`
	Enum        []string `json:"enum,omitempty"`
	MinLength   int      `json:"minLength,omitempty"`
	MaxLength   int      `json:"maxLength,omitempty"`
	Minimum     int      `json:"minimum,omitempty"`
	Maximum     int      `json:"maximum,omitempty"`
	Default     any      `json:"default,omitempty"`
}

func (s inputSchema) jsonSchema() json.RawMessage {
	schema, err := json.Marshal(struct {
		Type                 string              `json:"type"`
		Properties           map[string]property `json:"properties"`
		Required             []string            `json:"required,omitempty"`
		AdditionalProperties bool                `json:"additionalProperties"`
	}{Type: "object", Properties: s.properties, Required: s.required})
	if err != nil {
		// Схемы статические и состоят из строк и чисел.
		panic(fmt.Sprintf("readtools: encode input schema: %v", err))
	}
	return schema
}

// decode строго разбирает аргументы модели в dst. Пустые аргументы и null
// означают {}, null в отдельном аргументе — что он не задан.
func (s inputSchema) decode(args json.RawMessage, dst any) error {
	var fields map[string]json.RawMessage
	if len(strings.TrimSpace(string(args))) > 0 {
		if err := json.Unmarshal(args, &fields); err != nil {
			return invalid("arguments must be a single valid JSON object")
		}
	}
	// Имена сверяются явно: encoding/json сопоставил бы их без учёта регистра.
	for name := range fields {
		if _, ok := s.properties[name]; !ok {
			return invalid("unknown argument %q, allowed arguments: %s", clip(name, maxEchoRunes), strings.Join(s.names(), ", "))
		}
	}
	for _, name := range s.required {
		if raw, ok := fields[name]; !ok || string(raw) == "null" {
			return invalid("argument %q is required", name)
		}
	}
	if len(fields) == 0 {
		return nil
	}
	if err := json.Unmarshal(args, dst); err != nil {
		if typeErr, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
			return invalid("argument %q must be of type %s", typeErr.Field, s.properties[typeErr.Field].Type)
		}
		return invalid("arguments cannot be decoded")
	}
	return nil
}

func (s inputSchema) names() []string {
	names := make([]string, 0, len(s.properties))
	for name := range s.properties {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// intArg проверяет необязательное число по границам схемы.
func (s inputSchema) intArg(name string, value *int) (int, error) {
	p := s.properties[name]
	if value == nil {
		return p.Default.(int), nil
	}
	if *value < p.Minimum || *value > p.Maximum {
		return 0, invalid("argument %q must be between %d and %d", name, p.Minimum, p.Maximum)
	}
	return *value, nil
}

// enumArg проверяет необязательную строку по списку значений схемы.
func (s inputSchema) enumArg(name string, value *string) error {
	if value == nil || slices.Contains(s.properties[name].Enum, *value) {
		return nil
	}
	return invalid("argument %q must be one of: %s", name, strings.Join(s.properties[name].Enum, ", "))
}

// textArg проверяет строку, которую PostgreSQL не сможет принять.
func textArg(name, value string) error {
	if strings.ContainsRune(value, 0) {
		return invalid("argument %q must not contain NUL characters", name)
	}
	return nil
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", domain.ErrValidation, fmt.Sprintf(format, args...))
}

// dateRange — период в днях UTC, обе границы включительно; nil — не задана.
type dateRange struct {
	from, to *time.Time
}

func parseDateRange(fromArg, toArg *string) (dateRange, error) {
	from, _, err := parseDate("from", fromArg)
	if err != nil {
		return dateRange{}, err
	}
	to, toDay, err := parseDate("to", toArg)
	if err != nil {
		return dateRange{}, err
	}
	if from != nil && to != nil {
		end := *to
		if toDay {
			end = end.AddDate(0, 0, 1).Add(-time.Nanosecond)
		}
		if from.After(end) {
			return dateRange{}, invalid("argument \"from\" must not be after \"to\"")
		}
	}
	return dateRange{from: dayStart(from), to: dayStart(to)}, nil
}

// parseDate возвращает время в UTC и признак даты без времени.
func parseDate(name string, value *string) (*time.Time, bool, error) {
	if value == nil {
		return nil, false, nil
	}
	dayOnly := true
	t, err := time.Parse(dateLayout, *value)
	if err != nil {
		dayOnly = false
		if t, err = time.Parse(time.RFC3339, *value); err != nil {
			return nil, false, invalid("argument %q must be a date in YYYY-MM-DD or RFC3339 format", name)
		}
	}
	t = t.UTC()
	if t.Year() < 1970 || t.Year() > 9999 {
		return nil, false, invalid("argument %q is out of the supported date range", name)
	}
	return &t, dayOnly, nil
}

func dayStart(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return &day
}
