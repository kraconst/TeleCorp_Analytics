package config

import (
	"fmt"
	"os"
	"strings"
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
