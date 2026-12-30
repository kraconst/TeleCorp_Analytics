package opensearch

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/kraconst/GO_server/internal/domain"
)

type searchResponse struct {
	TimedOut bool `json:"timed_out"`
	Shards   struct {
		Failed int `json:"failed"`
	} `json:"_shards"`
	Hits *struct {
		Hits []searchHit `json:"hits"`
	} `json:"hits"`
}

type searchHit struct {
	ID    string  `json:"_id"`
	Score float64 `json:"_score"`
}

// The analyzer splits codes like W3-BETA into tokens. Matching either token
// alone also returns W3-ALFA. Keep normal multi-word queries unchanged.
var hyphenatedCode = regexp.MustCompile(`^[A-Za-z0-9]+(-[A-Za-z0-9]+)+$`)

// SearchFulltext — полнотекстовый поиск по полю text (анализатор russian) с фильтрами
// компании, аккаунтов, чата и дат в bool.filter.
//
// k вне 1..10000, CompanyID <= 0 или пустой query → domain.ErrValidation без запроса;
// пустой не-nil AccountIDs → пустой результат без запроса. Результат не nil.
func (c *Client) SearchFulltext(ctx context.Context, query string, f domain.MessageSearchFilter, k int) ([]domain.SearchHit, error) {
	const op = "full-text search"
	if strings.TrimSpace(query) == "" {
		return nil, fmt.Errorf("%w: opensearch %s: query is required", domain.ErrValidation, op)
	}
	filters, empty, err := searchFilters(op, f, k)
	if err != nil {
		return nil, err
	}
	if empty {
		return []domain.SearchHit{}, nil
	}
	match := "match"
	if hyphenatedCode.MatchString(strings.TrimSpace(query)) {
		match = "match_phrase"
	}
	body := map[string]any{
		"size":    k,
		"_source": false,
		"query": map[string]any{
			"bool": map[string]any{
				"must": []any{
					map[string]any{match: map[string]any{"text": map[string]any{"query": query}}},
				},
				"filter": filters,
			},
		},
	}
	return c.search(ctx, op, body)
}

// SearchVector — kNN-поиск по полю embedding. Фильтры передаются внутрь knn (efficient
// filtering), поэтому топ-k отбирается только среди разрешённых документов.
//
// Векторы выключены → domain.ErrUnavailable без запроса; k вне 1..10000 или CompanyID <= 0
// → domain.ErrValidation; длина вектора != размерности → domain.ErrBadGateway; пустой
// не-nil AccountIDs → пустой результат без запроса. Результат не nil.
func (c *Client) SearchVector(ctx context.Context, vector []float32, f domain.MessageSearchFilter, k int) ([]domain.SearchHit, error) {
	const op = "vector search"
	if !c.VectorsEnabled() {
		return nil, fmt.Errorf("%w: opensearch %s: vector search is disabled", domain.ErrUnavailable, op)
	}
	filters, empty, err := searchFilters(op, f, k)
	if err != nil {
		return nil, err
	}
	if err := c.checkVector(vector); err != nil {
		return nil, fmt.Errorf("opensearch %s: %w", op, err)
	}
	if empty {
		return []domain.SearchHit{}, nil
	}
	body := map[string]any{
		"size":    k,
		"_source": false,
		"query": map[string]any{
			"knn": map[string]any{
				"embedding": map[string]any{
					"vector": vector,
					"k":      k,
					"filter": map[string]any{"bool": map[string]any{"filter": filters}},
				},
			},
		},
	}
	return c.search(ctx, op, body)
}

// searchFilters строит обязательные фильтры доступа. empty == true означает, что
// разрешённых аккаунтов нет и запрос выполнять не нужно.
func searchFilters(op string, f domain.MessageSearchFilter, k int) (filters []any, empty bool, err error) {
	if k < 1 || k > maxSearchK {
		return nil, false, fmt.Errorf("%w: opensearch %s: k must be between 1 and %d", domain.ErrValidation, op, maxSearchK)
	}
	if f.CompanyID <= 0 {
		return nil, false, fmt.Errorf("%w: opensearch %s: invalid company_id", domain.ErrValidation, op)
	}
	if f.AccountIDs != nil && len(f.AccountIDs) == 0 {
		return nil, true, nil
	}
	filters = []any{map[string]any{"term": map[string]any{"company_id": f.CompanyID}}}
	if f.AccountIDs != nil {
		filters = append(filters, map[string]any{"terms": map[string]any{"account_id": f.AccountIDs}})
	}
	if len(f.ExcludedChatIDs) > 0 {
		// A previously indexed personal chat must not displace working hits from top K.
		excluded := map[string]any{"terms": map[string]any{"chat_id": f.ExcludedChatIDs}}
		filters = append(filters, map[string]any{"bool": map[string]any{"must_not": excluded}})
	}
	if f.ChatID != nil {
		filters = append(filters, map[string]any{"term": map[string]any{"chat_id": *f.ChatID}})
	}
	if f.From != nil || f.To != nil {
		bounds := map[string]any{}
		if f.From != nil {
			bounds["gte"] = formatTime(*f.From)
		}
		if f.To != nil {
			// To — день включительно: верхняя граница — начало следующего дня (исключительно).
			bounds["lt"] = formatTime(f.To.UTC().AddDate(0, 0, 1))
		}
		filters = append(filters, map[string]any{"range": map[string]any{"sent_at": bounds}})
	}
	return filters, false, nil
}

// search выполняет POST /{index}/_search и разбирает хиты. Ответ 404 (индекса нет) →
// domain.ErrUnavailable. Текст ошибок не содержит запрос, вектор и тело ответа.
func (c *Client) search(ctx context.Context, op string, body map[string]any) ([]domain.SearchHit, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("opensearch %s: cannot encode request", op)
	}
	resp, err := c.do(ctx, op, http.MethodPost, "/"+c.index+"/_search", contentTypeJSON, payload)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		// Индекс ещё не создан или удалён: это недоступность поиска (503), а не неверный ответ.
		drain(resp.Body)
		return nil, fmt.Errorf("%w: opensearch %s: index does not exist", domain.ErrUnavailable, op)
	}
	raw, err := readBody(ctx, op, resp)
	if err != nil {
		return nil, err
	}

	var parsed searchResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("%w: opensearch %s: invalid response JSON", domain.ErrBadGateway, op)
	}
	if parsed.TimedOut || parsed.Shards.Failed > 0 {
		// Частичный результат не выдаётся за полный.
		return nil, fmt.Errorf("%w: opensearch %s: incomplete result (timed out or shard failures)", domain.ErrUnavailable, op)
	}
	if parsed.Hits == nil {
		return nil, fmt.Errorf("%w: opensearch %s: response has no hits", domain.ErrBadGateway, op)
	}
	hits := make([]domain.SearchHit, 0, len(parsed.Hits.Hits))
	for _, h := range parsed.Hits.Hits {
		id, err := strconv.ParseInt(h.ID, 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("%w: opensearch %s: hit has a non-numeric _id", domain.ErrBadGateway, op)
		}
		hits = append(hits, domain.SearchHit{MessageID: id, Score: h.Score})
	}
	return hits, nil
}
