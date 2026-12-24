package opensearch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

// sentAtLayout — RFC 3339 в UTC с миллисекундами (точность типа date в OpenSearch).
const sentAtLayout = "2006-01-02T15:04:05.000Z07:00"

// EnsureIndex создаёт индекс с маппингом RFC 09, если его нет: HEAD /{index},
// при 404 — PUT /{index}. Ответ 400 resource_already_exists_exception (индекс создан
// параллельно) считается успехом.
func (c *Client) EnsureIndex(ctx context.Context) error {
	exists, err := c.indexExists(ctx)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	return c.createIndex(ctx)
}

func (c *Client) indexExists(ctx context.Context) (bool, error) {
	const op = "check index"
	resp, err := c.do(ctx, op, http.MethodHead, "/"+c.index, "", nil)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		drain(resp.Body)
		return false, nil
	}
	if err := statusError(resp); err != nil {
		return false, fmt.Errorf("opensearch %s: %w", op, err)
	}
	drain(resp.Body)
	return true, nil
}

func (c *Client) createIndex(ctx context.Context) error {
	const op = "create index"
	payload, err := json.Marshal(c.indexDefinition())
	if err != nil {
		return fmt.Errorf("opensearch %s: cannot encode request", op)
	}
	resp, err := c.do(ctx, op, http.MethodPut, "/"+c.index, contentTypeJSON, payload)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusBadRequest {
		if isAlreadyExists(resp.Body) {
			return nil
		}
		return fmt.Errorf("%w: opensearch %s: unexpected status %d", domain.ErrBadGateway, op, resp.StatusCode)
	}
	if err := statusError(resp); err != nil {
		return fmt.Errorf("opensearch %s: %w", op, err)
	}
	drain(resp.Body)
	return nil
}

// isAlreadyExists сообщает, что ответ 400 означает гонку создания индекса.
func isAlreadyExists(body io.Reader) bool {
	raw, err := io.ReadAll(io.LimitReader(body, maxDrainBytes))
	if err != nil {
		return false
	}
	var resp struct {
		Error struct {
			Type string `json:"type"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return false
	}
	return resp.Error.Type == "resource_already_exists_exception"
}

// indexDefinition — settings и mappings индекса (RFC 09, «Индекс OpenSearch»).
// Поле embedding есть только при включённых векторах.
func (c *Client) indexDefinition() map[string]any {
	properties := map[string]any{
		"message_id": map[string]any{"type": "long"},
		"company_id": map[string]any{"type": "long"},
		"account_id": map[string]any{"type": "long"},
		"chat_id":    map[string]any{"type": "long"},
		"sent_at":    map[string]any{"type": "date"},
		"text":       map[string]any{"type": "text", "analyzer": "russian"},
	}
	if c.VectorsEnabled() {
		properties["embedding"] = map[string]any{
			"type":      "knn_vector",
			"dimension": c.dimensions,
			"method": map[string]any{
				"name":       "hnsw",
				"engine":     "lucene",
				"space_type": "cosinesimil",
			},
		}
	}
	return map[string]any{
		"settings": map[string]any{
			"index": map[string]any{
				"knn":                true,
				"number_of_shards":   1,
				"number_of_replicas": 0,
			},
		},
		"mappings": map[string]any{
			"dynamic":    "strict",
			"properties": properties,
		},
	}
}

type bulkAction struct {
	Index bulkTarget `json:"index"`
}

type bulkTarget struct {
	Index string `json:"_index"`
	ID    string `json:"_id"`
}

// indexedDocument — документ индекса; поля совпадают с маппингом.
type indexedDocument struct {
	MessageID int64     `json:"message_id"`
	CompanyID int64     `json:"company_id"`
	AccountID int64     `json:"account_id"`
	ChatID    int64     `json:"chat_id"`
	SentAt    string    `json:"sent_at"`
	Text      string    `json:"text"`
	Embedding []float32 `json:"embedding,omitempty"`
}

type bulkResponse struct {
	Errors bool                      `json:"errors"`
	Items  []map[string]bulkItemInfo `json:"items"`
}

type bulkItemInfo struct {
	Status int `json:"status"`
}

// IndexDocuments выполняет bulk upsert (POST /_bulk, NDJSON) с _id = MessageID.
//
// Пустой вход → nil без запроса. Документ с MessageID или CompanyID <= 0 → domain.ErrValidation
// без запроса. Вектор включается, только если векторы включены и у документа он есть;
// длина != размерности или нечисловые значения → domain.ErrBadGateway без запроса.
// Если хотя бы один документ не принят: любой отказ 429/5xx → domain.ErrUnavailable,
// иначе domain.ErrBadGateway. Текст ошибки не содержит тексты сообщений.
func (c *Client) IndexDocuments(ctx context.Context, docs []domain.SearchDocument) error {
	const op = "bulk index"
	if len(docs) == 0 {
		return nil
	}
	var payload bytes.Buffer
	for i, doc := range docs {
		if doc.MessageID <= 0 || doc.CompanyID <= 0 {
			return fmt.Errorf("%w: opensearch %s: document %d has invalid message_id or company_id", domain.ErrValidation, op, i)
		}
		var embedding []float32
		if c.VectorsEnabled() && len(doc.Embedding) > 0 {
			if err := c.checkVector(doc.Embedding); err != nil {
				return fmt.Errorf("opensearch %s: document %d: %w", op, i, err)
			}
			embedding = doc.Embedding
		}
		action, err := json.Marshal(bulkAction{Index: bulkTarget{Index: c.index, ID: strconv.FormatInt(doc.MessageID, 10)}})
		if err != nil {
			return fmt.Errorf("opensearch %s: cannot encode request", op)
		}
		source, err := json.Marshal(indexedDocument{
			MessageID: doc.MessageID,
			CompanyID: doc.CompanyID,
			AccountID: doc.AccountID,
			ChatID:    doc.ChatID,
			SentAt:    formatTime(doc.SentAt),
			Text:      doc.Text,
			Embedding: embedding,
		})
		if err != nil {
			return fmt.Errorf("opensearch %s: cannot encode request", op)
		}
		payload.Write(action)
		payload.WriteByte('\n')
		payload.Write(source)
		payload.WriteByte('\n')
	}

	resp, err := c.do(ctx, op, http.MethodPost, "/_bulk", contentTypeNDJSON, payload.Bytes())
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := readBody(ctx, op, resp)
	if err != nil {
		return err
	}
	return checkBulkResponse(body, len(docs))
}

// checkBulkResponse проверяет, что каждый документ принят. В ошибку попадают только
// количество и статусы отказов, без причин: они могут содержать фрагменты документа.
func checkBulkResponse(body []byte, want int) error {
	const op = "bulk index"
	var resp bulkResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("%w: opensearch %s: invalid response JSON", domain.ErrBadGateway, op)
	}
	if len(resp.Items) != want {
		return fmt.Errorf("%w: opensearch %s: response has %d results for %d documents", domain.ErrBadGateway, op, len(resp.Items), want)
	}
	failed, retryable := 0, false
	var statuses []int
	for _, item := range resp.Items {
		result, ok := item["index"]
		if !ok || len(item) != 1 {
			return fmt.Errorf("%w: opensearch %s: unexpected result item", domain.ErrBadGateway, op)
		}
		code := result.Status
		if code >= 200 && code < 300 {
			continue
		}
		failed++
		if code == http.StatusTooManyRequests || (code >= 500 && code <= 599) {
			retryable = true
		}
		if !slices.Contains(statuses, code) {
			statuses = append(statuses, code)
		}
	}
	if failed == 0 {
		if resp.Errors {
			return fmt.Errorf("%w: opensearch %s: response reports errors without failed items", domain.ErrBadGateway, op)
		}
		return nil
	}
	slices.Sort(statuses)
	codes := make([]string, len(statuses))
	for i, code := range statuses {
		codes[i] = strconv.Itoa(code)
	}
	class := domain.ErrBadGateway
	if retryable {
		class = domain.ErrUnavailable
	}
	return fmt.Errorf("%w: opensearch %s: %d of %d documents rejected (statuses %s)", class, op, failed, want, strings.Join(codes, ", "))
}

// checkVector проверяет длину и конечность значений вектора.
func (c *Client) checkVector(vector []float32) error {
	if len(vector) != c.dimensions {
		return fmt.Errorf("%w: vector has %d dimensions, want %d", domain.ErrBadGateway, len(vector), c.dimensions)
	}
	for _, v := range vector {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return fmt.Errorf("%w: vector contains a non-finite value", domain.ErrBadGateway)
		}
	}
	return nil
}

func formatTime(t time.Time) string {
	return t.UTC().Format(sentAtLayout)
}
