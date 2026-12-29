package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

const (
	// MaxEmbeddingDimensions — верхняя граница размерности эмбеддингов (RFC 09, EMBEDDING_DIMENSIONS 1..4096).
	MaxEmbeddingDimensions = 4096
	// MaxEmbeddingInputRunes — длина (в символах), до которой обрезается каждый текст,
	// чтобы длинное сообщение не превышало лимит токенов модели эмбеддингов.
	MaxEmbeddingInputRunes = 8000

	embeddingsPath = "/embeddings"
	// maxEmbeddingResponseBytes — предел чтения успешного ответа: 100 векторов × 1536 float
	// занимают в JSON около 2–3 MiB, поэтому общий maxResponseBytes (1 MiB) мал.
	maxEmbeddingResponseBytes = 16 << 20
	// dimensionsModelPrefix — модели, которые принимают параметр dimensions. vLLM отклоняет
	// его для моделей без Matryoshka, в том числе bge-m3 (RFC 09, «Таймауты и внешние отказы»).
	dimensionsModelPrefix = "text-embedding-3"
)

var _ usecase.EmbeddingClient = (*EmbeddingClient)(nil)

// EmbeddingClient — OpenAI-совместимый клиент POST /embeddings (RFC 09).
// Ни API-ключ, ни тело ответа провайдера, ни входные тексты не попадают в ошибки.
type EmbeddingClient struct {
	recognizer     Recognizer
	endpoint       string
	apiKey         string
	model          string
	dimensions     int
	sendDimensions bool
	httpClient     *http.Client
	now            func() time.Time
}

// SetRecognizer подключает локальный NER до первого использования клиента.
func (c *EmbeddingClient) SetRecognizer(r Recognizer) { c.recognizer = r }

var embeddingMarker = regexp.MustCompile(`\[(?:PERSON|ORG|LOCATION|PHONE|EMAIL|TELEGRAM|CONTRACT|VALUE|скрыто)\]`)

type embeddingRequest struct {
	Model          string   `json:"model"`
	Input          []string `json:"input"`
	EncodingFormat string   `json:"encoding_format"`
	// Dimensions передаётся только моделям text-embedding-3-*; 0 опускается.
	Dimensions int `json:"dimensions,omitempty"`
}

type embeddingResponse struct {
	Data []embeddingDatum `json:"data"`
}

type embeddingDatum struct {
	Index     *int            `json:"index"`
	Embedding json.RawMessage `json:"embedding"`
}

// NewEmbeddingClient создаёт клиент эмбеддингов. Пустой baseURL заменяется на DefaultBaseURL,
// хвостовой "/" обрезается. dimensions — ожидаемая длина каждого вектора (1..4096),
// timeout задаёт http.Client.Timeout на весь запрос. Текст ошибок не содержит ключ и URL.
func NewEmbeddingClient(baseURL, apiKey, model string, dimensions int, timeout time.Duration) (*EmbeddingClient, error) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil, errors.New("ai embeddings: api key is required")
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return nil, errors.New("ai embeddings: model is required")
	}
	if dimensions < 1 || dimensions > MaxEmbeddingDimensions {
		return nil, fmt.Errorf("ai embeddings: dimensions must be between 1 and %d, got %d", MaxEmbeddingDimensions, dimensions)
	}
	if timeout <= 0 {
		return nil, fmt.Errorf("ai embeddings: timeout must be positive, got %s", timeout)
	}
	base, err := normalizeBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	return &EmbeddingClient{
		endpoint:       base + embeddingsPath,
		apiKey:         apiKey,
		model:          model,
		dimensions:     dimensions,
		sendDimensions: strings.HasPrefix(strings.ToLower(model), dimensionsModelPrefix),
		httpClient: &http.Client{
			Timeout: timeout,
			// Редиректы не выполняются: 3xx классифицируется как неожиданный статус (502),
			// а запрос с ключом и текстами не уходит на другой адрес.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		now: time.Now,
	}, nil
}

// EmbeddingModel возвращает имя модели для выбора порогов релевантности поиска.
func (c *EmbeddingClient) EmbeddingModel() string { return c.model }

// В одном пакете индексации бывают сообщения разных компаний. Повторы
// распознанного значения скрываем только в пределах одного текста. Для
// эмбеддингов не нужны ни обратный словарь, ни случайная часть метки.
func (c *EmbeddingClient) protectInputs(ctx context.Context, texts []string) ([]string, error) {
	fields := make([]string, len(texts))
	for i, text := range texts {
		text = strings.TrimSpace(text)
		if len(text) > maxPseudonymisationInputBytes {
			return nil, fmt.Errorf("%w: ai embeddings: %w", domain.ErrUnavailable, errPseudonymisationLimit)
		}
		fields[i] = pseudonymToken.ReplaceAllString(text, concealedValue)
	}
	entities, err := recognizeEntities(ctx, c.recognizer, fields)
	if err != nil {
		if errors.Is(err, domain.ErrUnavailable) {
			return nil, err
		}
		return nil, classifyTransportError(ctx, err)
	}
	for i := range fields {
		p := pseudonymiser{embedding: true}
		_, err := p.maskFieldPrefix(ctx, fields[i:i+1], entities[i:i+1], func(text string, spans []textSpan) string {
			return replaceSensitiveSpans(text, spans, func(value string) string { return "[" + p.kind(value) + "]" })
		})
		if errors.Is(err, errPseudonymisationLimit) {
			return nil, fmt.Errorf("%w: ai embeddings: %w", domain.ErrUnavailable, err)
		}
		if err != nil {
			return nil, classifyTransportError(ctx, err)
		}
		// Сначала распознаём весь адрес или номер, даже если он пересекает границу.
		fields[i] = truncateRunes(fields[i], MaxEmbeddingInputRunes)
	}
	return fields, nil
}

// EmbeddingQueryRedacted сообщает, что вместо запроса остались лишь
// заменители и разделители. Близость таких векторов не указывает на совпадение.
func (c *EmbeddingClient) EmbeddingQueryRedacted(ctx context.Context, query string) (bool, error) {
	inputs, err := c.protectInputs(ctx, []string{query})
	if err != nil {
		return false, err
	}
	return onlyEmbeddingMarkers(inputs[0]), nil
}

func onlyEmbeddingMarkers(input string) bool {
	rest := embeddingMarker.ReplaceAllString(input, "")
	return rest != input && !strings.ContainsFunc(rest, func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsNumber(r)
	})
}

// EmbedQuery проверяет и отправляет одну и ту же защищённую строку.
// Если остались лишь заменители и разделители, модель не вызывается.
func (c *EmbeddingClient) EmbedQuery(ctx context.Context, query string) (vector []float32, redacted bool, err error) {
	inputs, err := c.protectInputs(ctx, []string{query})
	if err != nil {
		return nil, false, err
	}
	if onlyEmbeddingMarkers(inputs[0]) {
		return nil, true, nil
	}
	vectors, err := c.embedProtected(ctx, inputs)
	if err != nil {
		return nil, false, err
	}
	return vectors[0], false, nil
}

// Embed возвращает по одному вектору на каждый текст в порядке входа.
//
// Пустой вход → пустой не-nil срез без запроса. Каждый текст обрезается по краям от
// пробелов и до MaxEmbeddingInputRunes символов; пустой после этого текст →
// domain.ErrValidation без запроса.
//
// Классификация ошибок совпадает с Client.AnalyzeChat: таймаут, отмена ctx и сетевой
// отказ → domain.ErrUnavailable; 429 и 5xx → domain.ErrUnavailable (+usecase.ErrAIRetryable);
// иные не-2xx, невалидный JSON, число векторов != len(texts), дубли или дыры в index,
// неверная размерность, null в координатах или нулевой вектор → domain.ErrBadGateway.
func (c *EmbeddingClient) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return [][]float32{}, nil
	}
	inputs, err := c.protectInputs(ctx, texts)
	if err != nil {
		return nil, err
	}
	return c.embedProtected(ctx, inputs)
}

func (c *EmbeddingClient) embedProtected(ctx context.Context, inputs []string) ([][]float32, error) {
	for i, input := range inputs {
		if input == "" {
			return nil, fmt.Errorf("%w: ai embeddings: input %d is empty", domain.ErrValidation, i)
		}
	}

	request := embeddingRequest{Model: c.model, Input: inputs, EncodingFormat: "float"}
	if c.sendDimensions {
		request.Dimensions = c.dimensions
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, errors.New("ai embeddings: cannot encode request")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, errors.New("ai embeddings: cannot build request")
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ai embeddings: %w", classifyTransportError(ctx, err))
	}
	defer resp.Body.Close()

	if err := statusError(resp, c.now()); err != nil {
		return nil, fmt.Errorf("ai embeddings: %w", err)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxEmbeddingResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("ai embeddings: %w", classifyBodyReadError(ctx, err))
	}
	if len(body) > maxEmbeddingResponseBytes {
		return nil, fmt.Errorf("%w: ai embeddings: response exceeds %d bytes", domain.ErrBadGateway, maxEmbeddingResponseBytes)
	}
	return parseEmbeddings(body, len(inputs), c.dimensions)
}

// parseEmbeddings разбирает ответ и упорядочивает векторы по data[].index.
// Текст ошибок не содержит фрагментов ответа.
func parseEmbeddings(body []byte, count, dimensions int) ([][]float32, error) {
	var resp embeddingResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("%w: ai embeddings: invalid response JSON", domain.ErrBadGateway)
	}
	if len(resp.Data) != count {
		return nil, fmt.Errorf("%w: ai embeddings: provider returned %d vectors for %d inputs", domain.ErrBadGateway, len(resp.Data), count)
	}
	vectors := make([][]float32, count)
	for _, datum := range resp.Data {
		if datum.Index == nil || *datum.Index < 0 || *datum.Index >= count {
			return nil, fmt.Errorf("%w: ai embeddings: provider returned a vector with missing or out-of-range index", domain.ErrBadGateway)
		}
		idx := *datum.Index
		if vectors[idx] != nil {
			return nil, fmt.Errorf("%w: ai embeddings: provider returned duplicate vector index %d", domain.ErrBadGateway, idx)
		}
		// encoding/json silently accepts null as zero in []float32. A numeric
		// array cannot otherwise contain the literal null.
		var vector []float32
		if bytes.Contains(datum.Embedding, []byte("null")) || json.Unmarshal(datum.Embedding, &vector) != nil {
			return nil, fmt.Errorf("%w: ai embeddings: invalid vector %d", domain.ErrBadGateway, idx)
		}
		if len(vector) != dimensions {
			return nil, fmt.Errorf("%w: ai embeddings: vector %d has %d dimensions, want %d", domain.ErrBadGateway, idx, len(vector), dimensions)
		}
		// Cosine similarity is undefined for a vector with zero norm.
		if !slices.ContainsFunc(vector, func(value float32) bool { return value != 0 }) {
			return nil, fmt.Errorf("%w: ai embeddings: zero vector %d", domain.ErrBadGateway, idx)
		}
		vectors[idx] = vector
	}
	return vectors, nil
}
