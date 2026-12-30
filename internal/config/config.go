package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"net/url"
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

// Значения конфигурации MCP и API-токенов (RFC 10, этап B).
const (
	DefaultAPITokenMaxTTL = 90 * 24 * time.Hour
	// MinAPITokenMaxTTL — нижняя граница API_TOKEN_MAX_TTL: срок токена задаётся целыми днями.
	MinAPITokenMaxTTL = 24 * time.Hour
)

const (
	DefaultAlertCheckInterval      = time.Minute
	DefaultTelegramSyncInitialDays = 30
	DefaultJWTTTL                  = 24 * time.Hour
	DefaultCORSOrigin              = "http://localhost:5173"
)

// Значения конфигурации поиска по сообщениям (RFC 09).
const (
	DefaultOpenSearchIndex     = "telecorp_messages"
	DefaultEmbeddingBaseURL    = "http://127.0.0.1:11434/v1"
	DefaultEmbeddingModel      = "bge-m3"
	DefaultEmbeddingDimensions = 1024
	MaxEmbeddingDimensions     = 4096
	// EmbeddingModelDisabled — значение EMBEDDING_MODEL (без учёта регистра), отключающее эмбеддинги.
	EmbeddingModelDisabled = "none"
)

type DBConfig struct {
	Host     string
	Port     string
	User     string
	Password string
	Name     string
	SSLMode  string
}

func (c DBConfig) DSN() string {
	u := &url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(c.User, c.Password),
		Host:   net.JoinHostPort(c.Host, c.Port),
		Path:   "/" + c.Name,
	}
	if c.SSLMode != "" {
		q := url.Values{}
		q.Set("sslmode", c.SSLMode)
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func (c DBConfig) String() string {
	return fmt.Sprintf("{Host:%s Port:%s User:%s Password:%s Name:%s SSLMode:%s}",
		c.Host, c.Port, c.User, maskSecret(c.Password), c.Name, c.SSLMode)
}

func (c DBConfig) GoString() string {
	return fmt.Sprintf("config.DBConfig{Host:%q, Port:%q, User:%q, Password:%q, Name:%q, SSLMode:%q}",
		c.Host, c.Port, c.User, maskSecret(c.Password), c.Name, c.SSLMode)
}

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

// MCPConfig — настройки MCP-сервера и API-токенов (RFC 10, этап B). Серверный AI-ключ не нужен.
type MCPConfig struct {
	Enabled bool
	// AllowedOrigins — допустимые значения заголовка Origin. Пустой список отклоняет любой
	// запрос с Origin; обычные MCP-клиенты этот заголовок не шлют.
	AllowedOrigins []string
	// TokenMaxTTL — наибольший срок действия API-токена.
	TokenMaxTTL time.Duration
}

type AlertConfig struct {
	CheckInterval time.Duration
}

type AuthConfig struct {
	JWTSecret          string
	JWTTTL             time.Duration
	Required           bool
	CORSAllowedOrigins []string
}

func (c AuthConfig) String() string {
	return fmt.Sprintf("{JWTSecret:%s JWTTTL:%s Required:%t CORSAllowedOrigins:%v}",
		maskSecret(c.JWTSecret), c.JWTTTL, c.Required, c.CORSAllowedOrigins)
}

func (c AuthConfig) GoString() string {
	return fmt.Sprintf("config.AuthConfig{JWTSecret:%q, JWTTTL:%d, Required:%t, CORSAllowedOrigins:%#v}",
		maskSecret(c.JWTSecret), int64(c.JWTTTL), c.Required, c.CORSAllowedOrigins)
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

// SearchConfig — подключение к OpenSearch (RFC 09). Пустой URL означает, что
// полнотекстовый и векторный поиск выключены и поиск идёт через PostgreSQL.
// Password не выводится через fmt (см. String/GoString).
type SearchConfig struct {
	URL      string
	Username string
	Password string
	// Index — префикс имени индекса (OPENSEARCH_INDEX).
	Index string
}

// Enabled сообщает, задан ли адрес OpenSearch.
func (c SearchConfig) Enabled() bool {
	return strings.TrimSpace(c.URL) != ""
}

// String возвращает представление без пароля и учётных данных в URL.
func (c SearchConfig) String() string {
	return fmt.Sprintf("{URL:%s Username:%s Password:%s Index:%s}",
		maskProxyURL(c.URL), c.Username, maskSecret(c.Password), c.Index)
}

// GoString возвращает представление для %#v без пароля и учётных данных в URL.
func (c SearchConfig) GoString() string {
	return fmt.Sprintf("config.SearchConfig{URL:%q, Username:%q, Password:%q, Index:%q}",
		maskProxyURL(c.URL), c.Username, maskSecret(c.Password), c.Index)
}

// EmbeddingConfig — OpenAI-совместимый провайдер эмбеддингов (RFC 09).
// По умолчанию используется локальная Ollama. Пустой APIKey или
// Model = "none" отключают эмбеддинги. APIKey не выводится через fmt.
type EmbeddingConfig struct {
	BaseURL    string
	APIKey     string
	Model      string
	Dimensions int
}

// Enabled сообщает, заданы ли ключ и модель, отличная от "none".
func (c EmbeddingConfig) Enabled() bool {
	model := strings.TrimSpace(c.Model)
	return strings.TrimSpace(c.APIKey) != "" && model != "" && !strings.EqualFold(model, EmbeddingModelDisabled)
}

// String возвращает представление без API-ключа и учётных данных в URL.
func (c EmbeddingConfig) String() string {
	return fmt.Sprintf("{BaseURL:%s APIKey:%s Model:%s Dimensions:%d}",
		maskProxyURL(c.BaseURL), maskSecret(c.APIKey), c.Model, c.Dimensions)
}

// GoString возвращает представление для %#v без API-ключа и учётных данных в URL.
func (c EmbeddingConfig) GoString() string {
	return fmt.Sprintf("config.EmbeddingConfig{BaseURL:%q, APIKey:%q, Model:%q, Dimensions:%d}",
		maskProxyURL(c.BaseURL), maskSecret(c.APIKey), c.Model, c.Dimensions)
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

type TelegramConfig struct {
	APIID           int
	APIHash         string
	Proxy           string
	SessionKey      []byte
	SyncEnabled     bool
	SyncInterval    time.Duration
	SyncBatchLimit  int
	SyncInitialDays int
}

// Configured reports whether a manual sync can use the server credentials.
func (c TelegramConfig) Configured() bool {
	return c.APIID > 0 && c.APIID <= math.MaxInt32 && strings.TrimSpace(c.APIHash) != "" && len(c.SessionKey) == 32
}

func (c TelegramConfig) String() string {
	return fmt.Sprintf("{APIID:%d APIHash:%s Proxy:%s SessionKey:%s SyncEnabled:%t SyncInterval:%s SyncBatchLimit:%d SyncInitialDays:%d}",
		c.APIID, maskSecret(c.APIHash), maskProxyURL(c.Proxy), maskBytes(c.SessionKey), c.SyncEnabled, c.SyncInterval, c.SyncBatchLimit, c.SyncInitialDays)
}

func (c TelegramConfig) GoString() string {
	return fmt.Sprintf("config.TelegramConfig{APIID:%d, APIHash:%q, Proxy:%q, SessionKey:%q, SyncEnabled:%t, SyncInterval:%d, SyncBatchLimit:%d, SyncInitialDays:%d}",
		c.APIID, maskSecret(c.APIHash), maskProxyURL(c.Proxy), maskBytes(c.SessionKey), c.SyncEnabled, int64(c.SyncInterval), c.SyncBatchLimit, c.SyncInitialDays)
}

func maskSecret(s string) string {
	if strings.TrimSpace(s) != "" {
		return "[REDACTED]"
	}
	return "[EMPTY]"
}

func maskBytes(b []byte) string {
	if len(b) > 0 {
		return "[REDACTED]"
	}
	return "[EMPTY]"
}

func maskProxyURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "[EMPTY]"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "[REDACTED]"
	}
	if u.User != nil {
		u.User = url.UserPassword("REDACTED", "REDACTED")
	}
	return u.String()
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

// loadMCP читает MCP_* и API_TOKEN_MAX_TTL. Ошибка перечисляет все некорректные переменные.
func loadMCP() (MCPConfig, error) {
	var errs []error
	enabled := true
	if raw := strings.TrimSpace(os.Getenv("MCP_ENABLED")); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			errs = append(errs, errors.New("config: MCP_ENABLED must be a boolean"))
		}
		enabled = value
	}
	var origins []string
	if raw := strings.TrimSpace(os.Getenv("MCP_ALLOWED_ORIGINS")); raw != "" {
		var err error
		if origins, err = parseOrigins("MCP_ALLOWED_ORIGINS", raw); err != nil {
			errs = append(errs, err)
		}
	}
	maxTTL, err := positiveDurationEnv("API_TOKEN_MAX_TTL", DefaultAPITokenMaxTTL)
	if err != nil {
		errs = append(errs, err)
	} else if maxTTL < MinAPITokenMaxTTL {
		errs = append(errs, errors.New("config: API_TOKEN_MAX_TTL must be at least 24h"))
	}
	if len(errs) > 0 {
		return MCPConfig{}, errors.Join(errs...)
	}
	return MCPConfig{Enabled: enabled, AllowedOrigins: origins, TokenMaxTTL: maxTTL}, nil
}

// loadSearch читает OPENSEARCH_*. Пароль не обрезается: он передаётся как есть.
func loadSearch() SearchConfig {
	index := strings.TrimSpace(os.Getenv("OPENSEARCH_INDEX"))
	if index == "" {
		index = DefaultOpenSearchIndex
	}
	return SearchConfig{
		URL:      strings.TrimSpace(os.Getenv("OPENSEARCH_URL")),
		Username: strings.TrimSpace(os.Getenv("OPENSEARCH_USERNAME")),
		Password: os.Getenv("OPENSEARCH_PASSWORD"),
		Index:    index,
	}
}

// loadEmbedding не направляет сообщения провайдеру саммари по умолчанию.
func loadEmbedding(aiCfg AIConfig) (EmbeddingConfig, error) {
	model := strings.TrimSpace(os.Getenv("EMBEDDING_MODEL"))
	switch {
	case model == "":
		model = DefaultEmbeddingModel
	case strings.EqualFold(model, EmbeddingModelDisabled):
		model = EmbeddingModelDisabled
	}
	defaultDimensions := DefaultEmbeddingDimensions
	if !strings.EqualFold(strings.SplitN(model, ":", 2)[0], DefaultEmbeddingModel) && model != EmbeddingModelDisabled {
		// Для ранее настроенных сторонних моделей сохраняем прежнюю размерность.
		defaultDimensions = 1536
	}
	dimensions, err := intRangeEnv("EMBEDDING_DIMENSIONS", defaultDimensions, 1, MaxEmbeddingDimensions)
	if err != nil {
		return EmbeddingConfig{}, err
	}
	aiURL := aiCfg.BaseURL
	if aiURL == "" {
		aiURL = DefaultAIBaseURL
	}
	baseURL := strings.TrimSpace(os.Getenv("EMBEDDING_API_BASE_URL"))
	if baseURL == "" {
		baseURL = DefaultEmbeddingBaseURL
		if strings.HasPrefix(model, "text-embedding-") {
			baseURL = aiURL
		}
	}
	apiKey := strings.TrimSpace(os.Getenv("EMBEDDING_API_KEY"))
	if apiKey == "" {
		// Ключ AI допустим только для того же явно выбранного адреса.
		switch strings.TrimRight(baseURL, "/") {
		case DefaultEmbeddingBaseURL, "http://localhost:11434/v1", "http://[::1]:11434/v1":
			apiKey = "local"
		case strings.TrimRight(aiURL, "/"):
			apiKey = aiCfg.APIKey
		}
	}
	return EmbeddingConfig{
		BaseURL:    baseURL,
		APIKey:     apiKey,
		Model:      model,
		Dimensions: dimensions,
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

func loadAuth() (AuthConfig, error) {
	var cfg AuthConfig
	if raw := strings.TrimSpace(os.Getenv("AUTH_REQUIRED")); raw != "" {
		required, err := strconv.ParseBool(raw)
		if err != nil {
			return AuthConfig{}, errors.New("config: AUTH_REQUIRED must be a boolean")
		}
		cfg.Required = required
	}
	cfg.JWTSecret = strings.TrimSpace(os.Getenv("JWT_SECRET"))
	if cfg.Required && cfg.JWTSecret == "" {
		return AuthConfig{}, errors.New("config: JWT_SECRET is required when AUTH_REQUIRED=true")
	}
	if cfg.JWTSecret != "" && len(cfg.JWTSecret) < 32 {
		return AuthConfig{}, errors.New("config: JWT_SECRET must contain at least 32 bytes")
	}

	ttl, err := positiveDurationEnv("JWT_TTL", DefaultJWTTTL)
	if err != nil {
		return AuthConfig{}, err
	}
	if ttl < time.Second {
		return AuthConfig{}, errors.New("config: JWT_TTL must be at least 1s")
	}
	cfg.JWTTTL = ttl

	origins := strings.TrimSpace(os.Getenv("CORS_ALLOWED_ORIGINS"))
	if origins == "" {
		origins = DefaultCORSOrigin
	}
	cfg.CORSAllowedOrigins, err = parseOrigins("CORS_ALLOWED_ORIGINS", origins)
	if err != nil {
		return AuthConfig{}, err
	}
	return cfg, nil
}

// parseOrigins разбирает список HTTP(S) origin через запятую; key — имя переменной для ошибки.
func parseOrigins(key, list string) ([]string, error) {
	var origins []string
	for _, raw := range strings.Split(list, ",") {
		origin := strings.TrimSpace(raw)
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
			u.User != nil || u.Path != "" || u.ForceQuery || u.RawQuery != "" || strings.Contains(origin, "#") {
			return nil, fmt.Errorf("config: %s must be a comma-separated list of HTTP(S) origins", key)
		}
		origins = append(origins, origin)
	}
	return origins, nil
}

func loadTelegram() TelegramConfig {
	apiID, err := strconv.ParseInt(strings.TrimSpace(os.Getenv("TELEGRAM_API_ID")), 10, 32)
	if err != nil || apiID <= 0 {
		apiID = 0
	}
	interval := time.Minute
	if value, err := time.ParseDuration(strings.TrimSpace(os.Getenv("TELEGRAM_SYNC_INTERVAL"))); err == nil && value > 0 {
		interval = value
	}
	batchLimit := 100
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("TELEGRAM_SYNC_BATCH_LIMIT"))); err == nil && value >= 1 && value <= 100 {
		batchLimit = value
	}
	initialDays := DefaultTelegramSyncInitialDays
	if value, err := strconv.Atoi(strings.TrimSpace(os.Getenv("TELEGRAM_SYNC_INITIAL_DAYS"))); err == nil && value > 0 {
		initialDays = value
	}

	proxy := strings.TrimSpace(os.Getenv("TELEGRAM_PROXY"))
	useProxy, useProxyErr := strconv.ParseBool(strings.TrimSpace(os.Getenv("USE_PROXY")))
	noProxy, _ := strconv.ParseBool(strings.TrimSpace(os.Getenv("TELEGRAM_NO_PROXY")))
	if noProxy || (useProxyErr == nil && !useProxy) {
		proxy = ""
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(os.Getenv("TELEGRAM_SESSION_KEY")))
	if err != nil || len(key) != 32 {
		key = nil
	}
	cfg := TelegramConfig{
		APIID:           int(apiID),
		APIHash:         strings.TrimSpace(os.Getenv("TELEGRAM_API_HASH")),
		Proxy:           proxy,
		SessionKey:      key,
		SyncInterval:    interval,
		SyncBatchLimit:  batchLimit,
		SyncInitialDays: initialDays,
	}
	enabled, _ := strconv.ParseBool(strings.TrimSpace(os.Getenv("TELEGRAM_SYNC_ENABLED")))
	cfg.SyncEnabled = enabled && cfg.Configured()
	return cfg
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

// positiveDurationEnv: пусто → fallback; иначе time.ParseDuration и > 0.
func positiveDurationEnv(key string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("config: %s must be a positive duration (e.g. 30s)", key)
	}
	return d, nil
}

// positiveIntEnv: пусто → fallback; иначе целое > 0.
func positiveIntEnv(key string, fallback int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("config: %s must be a positive integer", key)
	}
	return n, nil
}

// intRangeEnv: пусто → fallback; иначе целое в диапазоне [lo, hi].
func intRangeEnv(key string, fallback, lo, hi int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("config: %s must be an integer between %d and %d", key, lo, hi)
	}
	return n, nil
}

func getDurationEnvFirst(fallback time.Duration, keys ...string) time.Duration {
	for _, key := range keys {
		val := strings.TrimSpace(os.Getenv(key))
		if val == "" {
			continue
		}
		d, err := time.ParseDuration(val)
		if err != nil || d <= 0 {
			log.Printf("Invalid %s, using default %s", key, fallback)
			return fallback
		}
		return d
	}
	return fallback
}
