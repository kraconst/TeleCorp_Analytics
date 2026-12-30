package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Значения AI-конфигурации по умолчанию (RFC 02, D10).
const (
	DefaultAIBaseURL = "https://api.openai.com/v1"
	DefaultAITimeout = 30 * time.Second
	// MaxAITimeout — верхняя граница AI_TIMEOUT; исключает переполнение AI_TIMEOUT + 5s.
	MaxAITimeout         = 5 * time.Minute
	DefaultAIMaxMessages = 50
	DefaultAIMaxChars    = 12000
)

// Значения конфигурации AI-ассистента (RFC 10).
const (
	DefaultAssistantTimeout = 60 * time.Second
	// MaxAssistantTimeout — верхняя граница ASSISTANT_TIMEOUT, как у AI_TIMEOUT.
	MaxAssistantTimeout                = 5 * time.Minute
	DefaultAssistantMaxSteps           = 5
	MaxAssistantSteps                  = 10
	DefaultAssistantMaxHistoryMessages = 10
	DefaultAssistantMaxHistoryChars    = 8000
)

// NERConfig задаёт локальное распознавание сущностей перед отправкой текста моделям.
type NERConfig struct {
	Enabled bool
	URL     string
	Timeout time.Duration
}

// AIConfig — настройки OpenAI-совместимого провайдера (RFC 02, D10).
// Пустой APIKey означает, что AI отключён. APIKey не выводится через fmt (см. String/GoString).
type AIConfig struct {
	BaseURL     string
	APIKey      string
	Model       string
	Timeout     time.Duration
	MaxMessages int
	MaxChars    int
}

// AssistantConfig — настройки AI-ассистента (RFC 10). Адрес, ключ и таймаут одного
// обращения к LLM берутся из AIConfig.
type AssistantConfig struct {
	// Model — ASSISTANT_MODEL, по умолчанию AI_MODEL.
	Model string
	// Timeout — предел на весь запрос к ассистенту, включая все обращения к LLM.
	Timeout            time.Duration
	MaxSteps           int
	MaxHistoryMessages int
	MaxHistoryChars    int
}

// Enabled сообщает, задан ли API-ключ.
func (c AIConfig) Enabled() bool {
	return strings.TrimSpace(c.APIKey) != ""
}

// String возвращает представление без значения API-ключа.
func (c AIConfig) String() string {
	return fmt.Sprintf("{BaseURL:%s APIKey:%s Model:%s Timeout:%s MaxMessages:%d MaxChars:%d}",
		c.BaseURL, c.maskedKey(), c.Model, c.Timeout, c.MaxMessages, c.MaxChars)
}

// GoString возвращает представление для %#v без значения API-ключа.
func (c AIConfig) GoString() string {
	return fmt.Sprintf("config.AIConfig{BaseURL:%q, APIKey:%q, Model:%q, Timeout:%d, MaxMessages:%d, MaxChars:%d}",
		c.BaseURL, c.maskedKey(), c.Model, int64(c.Timeout), c.MaxMessages, c.MaxChars)
}

func (c AIConfig) maskedKey() string {
	if c.Enabled() {
		return "[REDACTED]"
	}
	return "[EMPTY]"
}

func loadNER() (NERConfig, error) {
	enabled, err := strconv.ParseBool(strings.TrimSpace(getEnv("NER_ENABLED", "true")))
	if err != nil {
		return NERConfig{}, errors.New("config: NER_ENABLED must be a boolean")
	}
	timeout, err := positiveDurationEnv("NER_TIMEOUT", 15*time.Second)
	if err != nil {
		return NERConfig{}, err
	}
	if timeout > MaxAITimeout {
		return NERConfig{}, errors.New("config: NER_TIMEOUT must be at most 5m")
	}
	return NERConfig{
		Enabled: enabled,
		URL:     strings.TrimSpace(getEnv("NER_URL", "http://127.0.0.1:8091")),
		Timeout: timeout,
	}, nil
}

// loadAssistant читает ASSISTANT_*. Пустая Model означает, что модель наследуется от AI_MODEL.
// Ошибка перечисляет все некорректные переменные.
func loadAssistant() (AssistantConfig, error) {
	var errs []error
	timeout, err := positiveDurationEnv("ASSISTANT_TIMEOUT", DefaultAssistantTimeout)
	if err != nil {
		errs = append(errs, err)
	} else if timeout > MaxAssistantTimeout {
		errs = append(errs, errors.New("config: ASSISTANT_TIMEOUT must be at most 5m"))
	}
	maxSteps, err := intRangeEnv("ASSISTANT_MAX_STEPS", DefaultAssistantMaxSteps, 1, MaxAssistantSteps)
	if err != nil {
		errs = append(errs, err)
	}
	maxHistoryMessages, err := positiveIntEnv("ASSISTANT_MAX_HISTORY_MESSAGES", DefaultAssistantMaxHistoryMessages)
	if err != nil {
		errs = append(errs, err)
	}
	maxHistoryChars, err := positiveIntEnv("ASSISTANT_MAX_HISTORY_CHARS", DefaultAssistantMaxHistoryChars)
	if err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return AssistantConfig{}, errors.Join(errs...)
	}
	return AssistantConfig{
		Model:              strings.TrimSpace(os.Getenv("ASSISTANT_MODEL")),
		Timeout:            timeout,
		MaxSteps:           maxSteps,
		MaxHistoryMessages: maxHistoryMessages,
		MaxHistoryChars:    maxHistoryChars,
	}, nil
}
