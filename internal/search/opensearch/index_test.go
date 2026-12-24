package opensearch

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

// --- EnsureIndex ---

const vectorMappingJSON = `{
	"settings": {"index": {"knn": true, "number_of_shards": 1, "number_of_replicas": 0}},
	"mappings": {
		"dynamic": "strict",
		"properties": {
			"message_id": {"type": "long"},
			"company_id": {"type": "long"},
			"account_id": {"type": "long"},
			"chat_id": {"type": "long"},
			"sent_at": {"type": "date"},
			"text": {"type": "text", "analyzer": "russian"},
			"embedding": {
				"type": "knn_vector",
				"dimension": 3,
				"method": {"name": "hnsw", "engine": "lucene", "space_type": "cosinesimil"}
			}
		}
	}
}`

const textMappingJSON = `{
	"settings": {"index": {"knn": true, "number_of_shards": 1, "number_of_replicas": 0}},
	"mappings": {
		"dynamic": "strict",
		"properties": {
			"message_id": {"type": "long"},
			"company_id": {"type": "long"},
			"account_id": {"type": "long"},
			"chat_id": {"type": "long"},
			"sent_at": {"type": "date"},
			"text": {"type": "text", "analyzer": "russian"}
		}
	}
}`

func TestEnsureIndex_CreatesVectorIndex(t *testing.T) {
	path := "/os/" + testVectorIndex
	s := newFakeServer(t, routes(t, map[string]response{
		"HEAD " + path: {http.StatusNotFound, ""},
		"PUT " + path:  {http.StatusOK, `{"acknowledged":true,"shards_acknowledged":true,"index":"` + testVectorIndex + `"}`},
	}))
	c := newTestClient(t, s.srv.URL+"/os/", nil)

	if err := c.EnsureIndex(context.Background()); err != nil {
		t.Fatalf("EnsureIndex: %v", err)
	}
	reqs := s.recorded()
	if len(reqs) != 2 || reqs[0].Method != http.MethodHead || reqs[1].Method != http.MethodPut {
		t.Fatalf("requests = %+v, want HEAD then PUT", reqs)
	}
	if !strings.HasPrefix(reqs[1].ContentType, "application/json") {
		t.Errorf("PUT Content-Type = %q, want application/json", reqs[1].ContentType)
	}
	assertJSONEqual(t, reqs[1].Body, vectorMappingJSON)
}

func TestEnsureIndex_CreatesTextIndexWithoutEmbedding(t *testing.T) {
	path := "/telecorp_messages-text"
	s := newFakeServer(t, routes(t, map[string]response{
		"HEAD " + path: {http.StatusNotFound, `{"error":"` + serverMarker + `"}`},
		"PUT " + path:  {http.StatusOK, `{"acknowledged":true}`},
	}))
	c := newTestClient(t, s.srv.URL, textOnly)

	if err := c.EnsureIndex(context.Background()); err != nil {
		t.Fatalf("EnsureIndex: %v", err)
	}
	reqs := s.recorded()
	if len(reqs) != 2 {
		t.Fatalf("requests = %d, want 2", len(reqs))
	}
	assertJSONEqual(t, reqs[1].Body, textMappingJSON)
	if strings.Contains(string(reqs[1].Body), "embedding") {
		t.Error("text-only mapping must not contain embedding")
	}
}

func TestEnsureIndex_ExistingIndexIsNotCreated(t *testing.T) {
	s := newFakeServer(t, routes(t, map[string]response{
		"HEAD /" + testVectorIndex: {http.StatusOK, ""},
	}))
	c := newTestClient(t, s.srv.URL, nil)

	if err := c.EnsureIndex(context.Background()); err != nil {
		t.Fatalf("EnsureIndex: %v", err)
	}
	if n := s.calls(); n != 1 {
		t.Errorf("requests = %d, want only HEAD", n)
	}
}

// Индекс создан параллельно другим экземпляром между HEAD и PUT.
func TestEnsureIndex_ConcurrentCreationIsSuccess(t *testing.T) {
	path := "/" + testVectorIndex
	s := newFakeServer(t, routes(t, map[string]response{
		"HEAD " + path: {http.StatusNotFound, ""},
		"PUT " + path: {http.StatusBadRequest, `{"error":{"root_cause":[{"type":"resource_already_exists_exception",` +
			`"reason":"index [` + testVectorIndex + `/abc] already exists"}],"type":"resource_already_exists_exception",` +
			`"reason":"index [` + testVectorIndex + `/abc] already exists","index":"` + testVectorIndex + `"},"status":400}`},
	}))
	c := newTestClient(t, s.srv.URL, nil)

	if err := c.EnsureIndex(context.Background()); err != nil {
		t.Fatalf("EnsureIndex: %v", err)
	}
	if n := s.calls(); n != 2 {
		t.Errorf("requests = %d, want 2", n)
	}
}

func TestEnsureIndex_Errors(t *testing.T) {
	path := "/" + testVectorIndex
	tests := []struct {
		name  string
		head  response
		put   *response
		class error
	}{
		{"HEAD 500", response{http.StatusInternalServerError, serverMarker}, nil, domain.ErrUnavailable},
		{"HEAD 429", response{http.StatusTooManyRequests, serverMarker}, nil, domain.ErrUnavailable},
		{"HEAD 403", response{http.StatusForbidden, serverMarker}, nil, domain.ErrBadGateway},
		{"PUT 503", response{http.StatusNotFound, ""}, &response{http.StatusServiceUnavailable, serverMarker}, domain.ErrUnavailable},
		{"PUT 400 mapping error", response{http.StatusNotFound, ""},
			&response{http.StatusBadRequest, `{"error":{"type":"mapper_parsing_exception","reason":"` + serverMarker + `"},"status":400}`}, domain.ErrBadGateway},
		{"PUT 400 not JSON", response{http.StatusNotFound, ""}, &response{http.StatusBadRequest, serverMarker}, domain.ErrBadGateway},
		{"PUT 401", response{http.StatusNotFound, ""}, &response{http.StatusUnauthorized, serverMarker + testPassword}, domain.ErrBadGateway},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			table := map[string]response{"HEAD " + path: tt.head}
			if tt.put != nil {
				table["PUT "+path] = *tt.put
			}
			s := newFakeServer(t, routes(t, table))
			c := newTestClient(t, s.srv.URL, nil)

			assertClass(t, c.EnsureIndex(context.Background()), tt.class)
			wantCalls := 1
			if tt.put != nil {
				wantCalls = 2
			}
			if n := s.calls(); n != wantCalls {
				t.Errorf("requests = %d, want %d", n, wantCalls)
			}
		})
	}
}

// --- IndexDocuments ---

func bulkOK(ids ...int64) string {
	items := make([]string, len(ids))
	for i, id := range ids {
		items[i] = fmt.Sprintf(`{"index":{"_index":"%s","_id":"%d","status":201,"result":"created"}}`, testVectorIndex, id)
	}
	return `{"took":3,"errors":false,"items":[` + strings.Join(items, ",") + `]}`
}

// bulkWithStatuses собирает ответ bulk; причина отказа содержит текст сообщения, как у mapper_parsing_exception.
func bulkWithStatuses(errorsFlag bool, statuses ...int) string {
	items := make([]string, len(statuses))
	for i, code := range statuses {
		if code >= 200 && code < 300 {
			items[i] = fmt.Sprintf(`{"index":{"_id":"%d","status":%d,"result":"created"}}`, i+1, code)
			continue
		}
		items[i] = fmt.Sprintf(`{"index":{"_id":"%d","status":%d,"error":{"type":"some_exception","reason":"failed to parse [%s] %s"}}}`,
			i+1, code, textMarker, serverMarker)
	}
	return `{"took":1,"errors":` + strconv.FormatBool(errorsFlag) + `,"items":[` + strings.Join(items, ",") + `]}`
}

func testDocs() []domain.SearchDocument {
	msk := time.FixedZone("MSK", 3*60*60)
	sentAt := time.Date(2026, 3, 10, 12, 30, 0, 0, msk)
	return []domain.SearchDocument{
		{MessageID: 101, CompanyID: 7, AccountID: 11, ChatID: 21, SentAt: sentAt, Text: "договор " + textMarker, Embedding: []float32{0.5, -0.25, 1}},
		{MessageID: 102, CompanyID: 7, AccountID: 12, ChatID: 22, SentAt: sentAt.Add(1500 * time.Millisecond), Text: "оплата"},
	}
}

// ndjsonLines делит тело bulk-запроса на строки; тело обязано заканчиваться переводом строки.
func ndjsonLines(t *testing.T, body []byte) []string {
	t.Helper()
	s := string(body)
	if !strings.HasSuffix(s, "\n") {
		t.Fatalf("bulk body must end with a newline: %q", s)
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

func TestIndexDocuments_BulkNDJSON(t *testing.T) {
	s := newFakeServer(t, routes(t, map[string]response{"POST /os/_bulk": {http.StatusOK, bulkOK(101, 102)}}))
	c := newTestClient(t, s.srv.URL+"/os", nil)

	if err := c.IndexDocuments(context.Background(), testDocs()); err != nil {
		t.Fatalf("IndexDocuments: %v", err)
	}
	req := s.onlyRequest(t)
	if req.ContentType != "application/x-ndjson" {
		t.Errorf("Content-Type = %q, want application/x-ndjson", req.ContentType)
	}
	lines := ndjsonLines(t, req.Body)
	want := []string{
		`{"index":{"_index":"` + testVectorIndex + `","_id":"101"}}`,
		`{"message_id":101,"company_id":7,"account_id":11,"chat_id":21,"sent_at":"2026-03-10T09:30:00.000Z",` +
			`"text":"договор ` + textMarker + `","embedding":[0.5,-0.25,1]}`,
		`{"index":{"_index":"` + testVectorIndex + `","_id":"102"}}`,
		`{"message_id":102,"company_id":7,"account_id":12,"chat_id":22,"sent_at":"2026-03-10T09:30:01.500Z","text":"оплата"}`,
	}
	if len(lines) != len(want) {
		t.Fatalf("bulk body has %d lines, want %d: %q", len(lines), len(want), req.Body)
	}
	for i := range want {
		assertJSONEqual(t, []byte(lines[i]), want[i])
	}
}

func TestIndexDocuments_TextIndexDropsEmbedding(t *testing.T) {
	s := newFakeServer(t, routes(t, map[string]response{"POST /_bulk": {http.StatusOK, bulkOK(101, 102)}}))
	c := newTestClient(t, s.srv.URL, textOnly)

	docs := testDocs()
	docs[0].Embedding = []float32{1, 2, 3, 4, 5} // длина не проверяется: векторы выключены
	if err := c.IndexDocuments(context.Background(), docs); err != nil {
		t.Fatalf("IndexDocuments: %v", err)
	}
	lines := ndjsonLines(t, s.onlyRequest(t).Body)
	if len(lines) != 4 {
		t.Fatalf("bulk body has %d lines, want 4", len(lines))
	}
	assertJSONEqual(t, []byte(lines[0]), `{"index":{"_index":"telecorp_messages-text","_id":"101"}}`)
	for _, line := range []string{lines[1], lines[3]} {
		var doc map[string]any
		if err := json.Unmarshal([]byte(line), &doc); err != nil {
			t.Fatalf("decode document: %v", err)
		}
		if _, ok := doc["embedding"]; ok {
			t.Errorf("text-only document must not contain embedding: %s", line)
		}
	}
}

func TestIndexDocuments_EmptyNoRequest(t *testing.T) {
	s := newFakeServer(t, reply(http.StatusOK, bulkOK()))
	c := newTestClient(t, s.srv.URL, nil)

	for _, docs := range [][]domain.SearchDocument{nil, {}} {
		if err := c.IndexDocuments(context.Background(), docs); err != nil {
			t.Errorf("IndexDocuments(%v): %v", docs, err)
		}
	}
	if n := s.calls(); n != 0 {
		t.Errorf("server called %d times, want 0", n)
	}
}

func TestIndexDocuments_InvalidInputNoRequest(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(d *domain.SearchDocument)
		class  error
	}{
		{"short vector", func(d *domain.SearchDocument) { d.Embedding = []float32{1, 2} }, domain.ErrBadGateway},
		{"long vector", func(d *domain.SearchDocument) { d.Embedding = []float32{1, 2, 3, 4} }, domain.ErrBadGateway},
		{"NaN in vector", func(d *domain.SearchDocument) { d.Embedding = []float32{1, float32(math.NaN()), 3} }, domain.ErrBadGateway},
		{"Inf in vector", func(d *domain.SearchDocument) { d.Embedding = []float32{1, float32(math.Inf(-1)), 3} }, domain.ErrBadGateway},
		{"zero message_id", func(d *domain.SearchDocument) { d.MessageID = 0 }, domain.ErrValidation},
		{"zero company_id", func(d *domain.SearchDocument) { d.CompanyID = 0 }, domain.ErrValidation},
		{"negative company_id", func(d *domain.SearchDocument) { d.CompanyID = -7 }, domain.ErrValidation},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newFakeServer(t, reply(http.StatusOK, bulkOK(101, 102)))
			c := newTestClient(t, s.srv.URL, nil)

			docs := testDocs()
			tt.mutate(&docs[1])
			assertClass(t, c.IndexDocuments(context.Background(), docs), tt.class)
			if n := s.calls(); n != 0 {
				t.Errorf("server called %d times, want 0", n)
			}
		})
	}
}

func TestIndexDocuments_RejectedDocuments(t *testing.T) {
	tests := []struct {
		name  string
		body  string
		class error
		want  string // фрагмент текста ошибки
	}{
		{"429 is retryable", bulkWithStatuses(true, 201, 429), domain.ErrUnavailable, "1 of 2 documents rejected (statuses 429)"},
		{"503 is retryable", bulkWithStatuses(true, 503, 201), domain.ErrUnavailable, "statuses 503"},
		{"400 is bad gateway", bulkWithStatuses(true, 201, 400), domain.ErrBadGateway, "statuses 400"},
		{"any 5xx wins over 400", bulkWithStatuses(true, 400, 500), domain.ErrUnavailable, "2 of 2 documents rejected (statuses 400, 500)"},
		{"failed item without errors flag", bulkWithStatuses(false, 201, 409), domain.ErrBadGateway, "statuses 409"},
		{"errors flag without failed items", bulkWithStatuses(true, 201, 200), domain.ErrBadGateway, "without failed items"},
		{"missing status", `{"errors":false,"items":[{"index":{"_id":"101","status":201}},{"index":{"_id":"102"}}]}`, domain.ErrBadGateway, "statuses 0"},
		{"fewer items", `{"errors":false,"items":[{"index":{"_id":"101","status":201}}]}`, domain.ErrBadGateway, "1 results for 2 documents"},
		{"no items", `{"errors":false}`, domain.ErrBadGateway, "0 results for 2 documents"},
		{"unexpected action", `{"errors":false,"items":[{"index":{"status":201}},{"create":{"status":201}}]}`, domain.ErrBadGateway, "unexpected result item"},
		{"not JSON", serverMarker + textMarker, domain.ErrBadGateway, "invalid response JSON"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newFakeServer(t, reply(http.StatusOK, tt.body))
			c := newTestClient(t, s.srv.URL, nil)

			err := c.IndexDocuments(context.Background(), testDocs())
			assertClass(t, err, tt.class)
			if err != nil && !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %q does not contain %q", err.Error(), tt.want)
			}
		})
	}
}

func TestIndexDocuments_StatusClasses(t *testing.T) {
	tests := []struct {
		status int
		class  error
	}{
		{http.StatusTooManyRequests, domain.ErrUnavailable},
		{http.StatusInternalServerError, domain.ErrUnavailable},
		{http.StatusServiceUnavailable, domain.ErrUnavailable},
		{http.StatusBadRequest, domain.ErrBadGateway},
		{http.StatusRequestEntityTooLarge, domain.ErrBadGateway},
		{http.StatusNotFound, domain.ErrBadGateway},
	}
	for _, tt := range tests {
		t.Run(strconv.Itoa(tt.status), func(t *testing.T) {
			s := newFakeServer(t, reply(tt.status, `{"error":"`+serverMarker+` `+textMarker+` `+testPassword+`"}`))
			c := newTestClient(t, s.srv.URL, nil)

			assertClass(t, c.IndexDocuments(context.Background(), testDocs()), tt.class)
			if n := s.calls(); n != 1 {
				t.Errorf("server called %d times, want 1 (client must not retry)", n)
			}
		})
	}
}
