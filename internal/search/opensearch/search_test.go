package opensearch

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

const searchPath = "/" + testVectorIndex + "/_search"

const twoHitsResponse = `{"took":2,"timed_out":false,"_shards":{"total":1,"successful":1,"skipped":0,"failed":0},` +
	`"hits":{"total":{"value":2,"relation":"eq"},"max_score":3.5,"hits":[` +
	`{"_index":"` + testVectorIndex + `","_id":"42","_score":3.5},` +
	`{"_index":"` + testVectorIndex + `","_id":"7","_score":1.25}]}}`

func int64Ptr(v int64) *int64 { return &v }

func timePtr(t time.Time) *time.Time { return &t }

func fullFilter() domain.MessageSearchFilter {
	return domain.MessageSearchFilter{
		CompanyID:  7,
		AccountIDs: []int64{11, 12},
		ChatID:     int64Ptr(21),
		From:       timePtr(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)),
		To:         timePtr(time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)),
	}
}

const fullFilterJSON = `[
	{"term": {"company_id": 7}},
	{"terms": {"account_id": [11, 12]}},
	{"term": {"chat_id": 21}},
	{"range": {"sent_at": {"gte": "2026-03-01T00:00:00.000Z", "lt": "2026-03-11T00:00:00.000Z"}}}
]`

var wantTwoHits = []domain.SearchHit{{MessageID: 42, Score: 3.5}, {MessageID: 7, Score: 1.25}}

func TestSearchFulltext_RequestAndHits(t *testing.T) {
	s := newFakeServer(t, routes(t, map[string]response{"POST " + searchPath: {http.StatusOK, twoHitsResponse}}))
	c := newTestClient(t, s.srv.URL, nil)

	query := "договоры " + queryMarker
	hits, err := c.SearchFulltext(context.Background(), query, fullFilter(), 30)
	if err != nil {
		t.Fatalf("SearchFulltext: %v", err)
	}
	if !reflect.DeepEqual(hits, wantTwoHits) {
		t.Errorf("hits = %+v, want %+v", hits, wantTwoHits)
	}
	req := s.onlyRequest(t)
	if !strings.HasPrefix(req.ContentType, "application/json") || req.Accept != "application/json" {
		t.Errorf("Content-Type/Accept = %q/%q, want application/json", req.ContentType, req.Accept)
	}
	assertJSONEqual(t, req.Body, `{
		"size": 30,
		"_source": false,
		"query": {"bool": {
			"must": [{"match": {"text": {"query": "договоры `+queryMarker+`"}}}],
			"filter": `+fullFilterJSON+`
		}}
	}`)
}

func TestSearchFulltext_IdentifierPhrase(t *testing.T) {
	s := newFakeServer(t, routes(t, map[string]response{"POST " + searchPath: {http.StatusOK, twoHitsResponse}}))
	c := newTestClient(t, s.srv.URL, nil)
	if _, err := c.SearchFulltext(t.Context(), "W3-BETA", fullFilter(), 10); err != nil {
		t.Fatal(err)
	}
	assertJSONEqual(t, s.onlyRequest(t).Body, `{
		"size": 10, "_source": false,
		"query": {"bool": {
			"must": [{"match_phrase": {"text": {"query": "W3-BETA"}}}],
			"filter": `+fullFilterJSON+`
		}}
	}`)
}

// RFC 09: фильтр компании и аккаунтов передаётся внутрь knn (efficient filtering).
func TestSearchVector_FilterInsideKNN(t *testing.T) {
	s := newFakeServer(t, routes(t, map[string]response{"POST " + searchPath: {http.StatusOK, twoHitsResponse}}))
	c := newTestClient(t, s.srv.URL, nil)

	hits, err := c.SearchVector(context.Background(), []float32{0.5, -0.25, 1}, fullFilter(), 15)
	if err != nil {
		t.Fatalf("SearchVector: %v", err)
	}
	if !reflect.DeepEqual(hits, wantTwoHits) {
		t.Errorf("hits = %+v, want %+v", hits, wantTwoHits)
	}
	assertJSONEqual(t, s.onlyRequest(t).Body, `{
		"size": 15,
		"_source": false,
		"query": {"knn": {"embedding": {
			"vector": [0.5, -0.25, 1],
			"k": 15,
			"filter": {"bool": {"filter": `+fullFilterJSON+`}}
		}}}
	}`)
}

func TestSearch_FilterVariants(t *testing.T) {
	day := time.Date(2026, 2, 28, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		filter domain.MessageSearchFilter
		want   string
	}{
		{"company only (owner, all accounts)", domain.MessageSearchFilter{CompanyID: 9},
			`[{"term": {"company_id": 9}}]`},
		{"manager accounts", domain.MessageSearchFilter{CompanyID: 9, AccountIDs: []int64{5}},
			`[{"term": {"company_id": 9}}, {"terms": {"account_id": [5]}}]`},
		{"chat only", domain.MessageSearchFilter{CompanyID: 9, ChatID: int64Ptr(3)},
			`[{"term": {"company_id": 9}}, {"term": {"chat_id": 3}}]`},
		{"from only", domain.MessageSearchFilter{CompanyID: 9, From: timePtr(day)},
			`[{"term": {"company_id": 9}}, {"range": {"sent_at": {"gte": "2026-02-28T00:00:00.000Z"}}}]`},
		{"to only crosses month end", domain.MessageSearchFilter{CompanyID: 9, To: timePtr(day)},
			`[{"term": {"company_id": 9}}, {"range": {"sent_at": {"lt": "2026-03-01T00:00:00.000Z"}}}]`},
		{"same day", domain.MessageSearchFilter{CompanyID: 9, From: timePtr(day), To: timePtr(day)},
			`[{"term": {"company_id": 9}}, {"range": {"sent_at": {"gte": "2026-02-28T00:00:00.000Z", "lt": "2026-03-01T00:00:00.000Z"}}}]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newFakeServer(t, reply(http.StatusOK, twoHitsResponse))
			c := newTestClient(t, s.srv.URL, nil)

			if _, err := c.SearchFulltext(context.Background(), "запрос", tt.filter, 5); err != nil {
				t.Fatalf("SearchFulltext: %v", err)
			}
			if _, err := c.SearchVector(context.Background(), []float32{1, 0, 0}, tt.filter, 5); err != nil {
				t.Fatalf("SearchVector: %v", err)
			}
			reqs := s.recorded()
			if len(reqs) != 2 {
				t.Fatalf("requests = %d, want 2", len(reqs))
			}
			var fulltext struct {
				Query struct {
					Bool struct {
						Filter json.RawMessage `json:"filter"`
					} `json:"bool"`
				} `json:"query"`
			}
			if err := json.Unmarshal(reqs[0].Body, &fulltext); err != nil {
				t.Fatalf("decode full-text request: %v", err)
			}
			assertJSONEqual(t, fulltext.Query.Bool.Filter, tt.want)

			var vector struct {
				Query struct {
					KNN struct {
						Embedding struct {
							Filter struct {
								Bool struct {
									Filter json.RawMessage `json:"filter"`
								} `json:"bool"`
							} `json:"filter"`
						} `json:"embedding"`
					} `json:"knn"`
				} `json:"query"`
			}
			if err := json.Unmarshal(reqs[1].Body, &vector); err != nil {
				t.Fatalf("decode vector request: %v", err)
			}
			assertJSONEqual(t, vector.Query.KNN.Embedding.Filter.Bool.Filter, tt.want)
		})
	}
}

// RFC 09: у менеджера нет аккаунтов → пустая выдача без обращения к OpenSearch.
func TestSearch_EmptyAccountListNoRequest(t *testing.T) {
	s := newFakeServer(t, reply(http.StatusOK, twoHitsResponse))
	c := newTestClient(t, s.srv.URL, nil)
	f := domain.MessageSearchFilter{CompanyID: 7, AccountIDs: []int64{}}

	hits, err := c.SearchFulltext(context.Background(), queryMarker, f, 10)
	if err != nil || hits == nil || len(hits) != 0 {
		t.Errorf("SearchFulltext = %v, %v; want empty non-nil result", hits, err)
	}
	hits, err = c.SearchVector(context.Background(), []float32{1, 0, 0}, f, 10)
	if err != nil || hits == nil || len(hits) != 0 {
		t.Errorf("SearchVector = %v, %v; want empty non-nil result", hits, err)
	}
	if n := s.calls(); n != 0 {
		t.Errorf("server called %d times, want 0", n)
	}
}

func TestSearch_InvalidInputNoRequest(t *testing.T) {
	vec := []float32{1, 0, 0}
	tests := []struct {
		name  string
		call  func(c *Client) ([]domain.SearchHit, error)
		class error
	}{
		{"full-text zero company", func(c *Client) ([]domain.SearchHit, error) {
			return c.SearchFulltext(context.Background(), queryMarker, domain.MessageSearchFilter{}, 10)
		}, domain.ErrValidation},
		{"full-text negative company with empty accounts", func(c *Client) ([]domain.SearchHit, error) {
			return c.SearchFulltext(context.Background(), queryMarker, domain.MessageSearchFilter{CompanyID: -1, AccountIDs: []int64{}}, 10)
		}, domain.ErrValidation},
		{"full-text zero k", func(c *Client) ([]domain.SearchHit, error) {
			return c.SearchFulltext(context.Background(), queryMarker, testFilter(), 0)
		}, domain.ErrValidation},
		{"full-text too large k", func(c *Client) ([]domain.SearchHit, error) {
			return c.SearchFulltext(context.Background(), queryMarker, testFilter(), maxSearchK+1)
		}, domain.ErrValidation},
		{"full-text blank query", func(c *Client) ([]domain.SearchHit, error) {
			return c.SearchFulltext(context.Background(), " \t", testFilter(), 10)
		}, domain.ErrValidation},
		{"vector zero company", func(c *Client) ([]domain.SearchHit, error) {
			return c.SearchVector(context.Background(), vec, domain.MessageSearchFilter{}, 10)
		}, domain.ErrValidation},
		{"vector negative k", func(c *Client) ([]domain.SearchHit, error) {
			return c.SearchVector(context.Background(), vec, testFilter(), -1)
		}, domain.ErrValidation},
		{"vector wrong length", func(c *Client) ([]domain.SearchHit, error) {
			return c.SearchVector(context.Background(), []float32{1, 0}, testFilter(), 10)
		}, domain.ErrBadGateway},
		{"vector nil", func(c *Client) ([]domain.SearchHit, error) {
			return c.SearchVector(context.Background(), nil, testFilter(), 10)
		}, domain.ErrBadGateway},
		{"vector wrong length with empty accounts", func(c *Client) ([]domain.SearchHit, error) {
			return c.SearchVector(context.Background(), []float32{1, 0, 0, 0}, domain.MessageSearchFilter{CompanyID: 7, AccountIDs: []int64{}}, 10)
		}, domain.ErrBadGateway},
		{"vector NaN", func(c *Client) ([]domain.SearchHit, error) {
			return c.SearchVector(context.Background(), []float32{1, float32(math.NaN()), 0}, testFilter(), 10)
		}, domain.ErrBadGateway},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newFakeServer(t, reply(http.StatusOK, twoHitsResponse))
			c := newTestClient(t, s.srv.URL, nil)

			hits, err := tt.call(c)
			if hits != nil {
				t.Error("hits must be nil on error")
			}
			assertClass(t, err, tt.class)
			if n := s.calls(); n != 0 {
				t.Errorf("server called %d times, want 0", n)
			}
		})
	}
}

// RFC 09: EMBEDDING_MODEL=none → векторный поиск недоступен (503) без обращения к OpenSearch.
func TestSearchVector_DisabledIsUnavailable(t *testing.T) {
	s := newFakeServer(t, reply(http.StatusOK, twoHitsResponse))
	c := newTestClient(t, s.srv.URL, textOnly)

	hits, err := c.SearchVector(context.Background(), []float32{1, 0, 0}, testFilter(), 10)
	if hits != nil {
		t.Error("hits must be nil on error")
	}
	assertClass(t, err, domain.ErrUnavailable)
	if n := s.calls(); n != 0 {
		t.Errorf("server called %d times, want 0", n)
	}

	// Полнотекстовый поиск при этом работает и идёт в индекс "<prefix>-text".
	s2 := newFakeServer(t, routes(t, map[string]response{"POST /telecorp_messages-text/_search": {http.StatusOK, twoHitsResponse}}))
	c2 := newTestClient(t, s2.srv.URL, textOnly)
	if _, err := c2.SearchFulltext(context.Background(), "договоры", testFilter(), 10); err != nil {
		t.Fatalf("SearchFulltext: %v", err)
	}
}

func TestSearch_EmptyAndNullScoreHits(t *testing.T) {
	tests := []struct {
		name string
		body string
		want []domain.SearchHit
	}{
		{"no hits", `{"timed_out":false,"_shards":{"failed":0},"hits":{"total":{"value":0},"hits":[]}}`, []domain.SearchHit{}},
		{"hits array omitted", `{"hits":{"total":{"value":0}}}`, []domain.SearchHit{}},
		{"null score", `{"hits":{"hits":[{"_id":"5","_score":null}]}}`, []domain.SearchHit{{MessageID: 5}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newFakeServer(t, reply(http.StatusOK, tt.body))
			c := newTestClient(t, s.srv.URL, nil)

			hits, err := c.SearchFulltext(context.Background(), "запрос", testFilter(), 10)
			if err != nil {
				t.Fatalf("SearchFulltext: %v", err)
			}
			if hits == nil || !reflect.DeepEqual(hits, tt.want) {
				t.Errorf("hits = %#v, want %#v", hits, tt.want)
			}
		})
	}
}

func TestSearch_InvalidResponse(t *testing.T) {
	tests := []struct {
		name  string
		body  string
		class error
	}{
		{"not JSON", serverMarker, domain.ErrBadGateway},
		{"no hits object", `{"took":1,"note":"` + serverMarker + `"}`, domain.ErrBadGateway},
		{"non-numeric _id", `{"hits":{"hits":[{"_id":"` + serverMarker + `","_score":1}]}}`, domain.ErrBadGateway},
		{"zero _id", `{"hits":{"hits":[{"_id":"0","_score":1}]}}`, domain.ErrBadGateway},
		{"negative _id", `{"hits":{"hits":[{"_id":"-5","_score":1}]}}`, domain.ErrBadGateway},
		{"overflowing _id", `{"hits":{"hits":[{"_id":"92233720368547758070","_score":1}]}}`, domain.ErrBadGateway},
		{"numeric _id type", `{"hits":{"hits":[{"_id":42,"_score":1}]}}`, domain.ErrBadGateway},
		{"timed out", `{"timed_out":true,"hits":{"hits":[{"_id":"1","_score":1}]}}`, domain.ErrUnavailable},
		{"shard failures", `{"_shards":{"total":1,"failed":1},"hits":{"hits":[]}}`, domain.ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newFakeServer(t, reply(http.StatusOK, tt.body))
			c := newTestClient(t, s.srv.URL, nil)

			hits, err := c.SearchVector(context.Background(), []float32{1, 0, 0}, testFilter(), 10)
			if hits != nil {
				t.Error("hits must be nil on error")
			}
			assertClass(t, err, tt.class)
		})
	}
}

func TestSearch_StatusClasses(t *testing.T) {
	tests := []struct {
		status int
		class  error
	}{
		{http.StatusTooManyRequests, domain.ErrUnavailable},
		{http.StatusInternalServerError, domain.ErrUnavailable},
		{http.StatusBadGateway, domain.ErrUnavailable},
		{http.StatusServiceUnavailable, domain.ErrUnavailable},
		{http.StatusGatewayTimeout, domain.ErrUnavailable},
		{http.StatusBadRequest, domain.ErrBadGateway},
		{http.StatusUnauthorized, domain.ErrBadGateway},
		{http.StatusForbidden, domain.ErrBadGateway},
		// Индекс ещё не создан или удалён (RFC 09, «Граничные случаи»).
		{http.StatusNotFound, domain.ErrUnavailable},
		{http.StatusMovedPermanently, domain.ErrBadGateway},
	}
	body := `{"error":{"reason":"` + serverMarker + ` ` + queryMarker + ` ` + testPassword + `"}}`
	for _, tt := range tests {
		t.Run(strconv.Itoa(tt.status), func(t *testing.T) {
			s := newFakeServer(t, reply(tt.status, body))
			c := newTestClient(t, s.srv.URL, nil)

			_, err := c.SearchFulltext(context.Background(), queryMarker, testFilter(), 10)
			assertClass(t, err, tt.class)
			_, err = c.SearchVector(context.Background(), []float32{1, 0, 0}, testFilter(), 10)
			assertClass(t, err, tt.class)
			if n := s.calls(); n != 2 {
				t.Errorf("server called %d times, want 2 (client must not retry)", n)
			}
		})
	}
}
