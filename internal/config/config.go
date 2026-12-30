package config

import (
	"errors"
	"log"
	"os"
	"strings"
	"time"
)

const (
	DefaultAlertCheckInterval      = time.Minute
	DefaultTelegramSyncInitialDays = 30
	DefaultJWTTTL                  = 24 * time.Hour
	DefaultCORSOrigin              = "http://localhost:5173"
)

type AlertConfig struct {
	CheckInterval time.Duration
}

type Config struct {
	Addr      string
	DB        DBConfig
	Telegram  TelegramConfig
	AI        AIConfig
	NER       NERConfig
	Assistant AssistantConfig
	MCP       MCPConfig
	Search    SearchConfig
	Embedding EmbeddingConfig
	Alerts    AlertConfig
	Auth      AuthConfig
	Email     EmailConfig
}

// Load читает конфигурацию из окружения. Ошибка содержит имена некорректных переменных,
// но не их значения.
func Load() (Config, error) {
	var errs []error

	timeout, err := positiveDurationEnv("AI_TIMEOUT", DefaultAITimeout)
	if err != nil {
		errs = append(errs, err)
	} else if timeout > MaxAITimeout {
		errs = append(errs, errors.New("config: AI_TIMEOUT must be at most 5m"))
	}
	maxMessages, err := positiveIntEnv("AI_MAX_MESSAGES", DefaultAIMaxMessages)
	if err != nil {
		errs = append(errs, err)
	}
	maxChars, err := positiveIntEnv("AI_MAX_CHARS", DefaultAIMaxChars)
	if err != nil {
		errs = append(errs, err)
	}
	ner, err := loadNER()
	if err != nil {
		errs = append(errs, err)
	}
	assistant, err := loadAssistant()
	if err != nil {
		errs = append(errs, err)
	}
	mcpCfg, err := loadMCP()
	if err != nil {
		errs = append(errs, err)
	}
	aiCfg := AIConfig{
		BaseURL:     strings.TrimSpace(getEnv("AI_API_BASE_URL", DefaultAIBaseURL)),
		APIKey:      strings.TrimSpace(os.Getenv("AI_API_KEY")),
		Model:       strings.TrimSpace(os.Getenv("AI_MODEL")),
		Timeout:     timeout,
		MaxMessages: maxMessages,
		MaxChars:    maxChars,
	}
	embedding, err := loadEmbedding(aiCfg)
	if err != nil {
		errs = append(errs, err)
	}
	auth, err := loadAuth()
	if err != nil {
		errs = append(errs, err)
	}
	email, err := loadEmail()
	if err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}

	if assistant.Model == "" {
		assistant.Model = aiCfg.Model
	}
	return Config{
		Addr: getEnv("HTTP_ADDR", ":8080"),
		DB: DBConfig{
			Host:     getEnv("DB_HOST", "localhost"),
			Port:     getEnv("DB_PORT", "5432"),
			User:     getEnv("DB_USER", "telecorp"),
			Password: getEnv("DB_PASSWORD", "telecorp_secret"),
			Name:     getEnv("DB_NAME", "telecorp_db"),
			SSLMode:  getEnv("DB_SSLMODE", "disable"),
		},
		Telegram:  loadTelegram(),
		AI:        aiCfg,
		NER:       ner,
		Assistant: assistant,
		MCP:       mcpCfg,
		Search:    loadSearch(),
		Embedding: embedding,
		Alerts: AlertConfig{
			CheckInterval: getDurationEnvFirst(DefaultAlertCheckInterval, "NO_REPLY_CHECK_INTERVAL", "ALERT_CHECK_INTERVAL"),
		},
		Auth:  auth,
		Email: email,
	}, nil
}

// Must загружает конфигурацию и завершает процесс при ошибке.
func Must() Config {
	cfg, err := Load()
	if err != nil {
		log.Fatalf("invalid configuration: %v", err)
	}
	return cfg
}
