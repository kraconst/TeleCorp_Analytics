package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
)

// Тесты клиента эмбеддингов используют хелперы client_test.go (newStubServer, respondWith,
// assertErrClass, assertNoLeak, newBlockingServer) и только loopback httptest.Server.

const (
	testEmbeddingModel = "text-embedding-3-small"
	testEmbeddingDims  = 4
	// inputMarker — фрагмент входного текста; не должен попадать в тексты ошибок.
	inputMarker = "INPUT-TEXT-MARKER-5d1e"
)

func newTestEmbeddingClient(t *testing.T, baseURL, model string, dims int, timeout time.Duration) *EmbeddingClient {
	t.Helper()
	c, err := NewEmbeddingClient(baseURL, testAPIKey, model, dims, timeout)
	if err != nil {
		t.Fatalf("NewEmbeddingClient: %v", err)
	}
	return c
}

func TestEmbeddingClientEmbeddingModel(t *testing.T) {
	const model = "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2"
	c := newTestEmbeddingClient(t, "http://127.0.0.1:11434/v1", " "+model+" ", 384, time.Second)
	if c.EmbeddingModel() != model {
		t.Error("EmbeddingModel must return only the trimmed model name")
	}
}

// testVector — детерминированный вектор длины dims, различимый по seed.
func testVector(seed, dims int) []float32 {
	v := make([]float32, dims)
	for i := range v {
		v[i] = float32(seed) + float32(i)/8
	}
	return v
}

// embeddingsBody собирает ответ провайдера; data — пары (index, вектор) в порядке выдачи.
func embeddingsBody(t *testing.T, data ...any) string {
	t.Helper()
	items := make([]any, 0, len(data))
	for _, d := range data {
		items = append(items, d)
	}
	b, err := json.Marshal(map[string]any{"object": "list", "model": testEmbeddingModel, "data": items})
	if err != nil {
		t.Fatalf("marshal embeddings body: %v", err)
	}
	return string(b)
}

func datum(index int, vector []float32) map[string]any {
	return map[string]any{"object": "embedding", "index": index, "embedding": vector}
}

// decodeJSONObject разбирает тело запроса в map с json.Number для точного сравнения.
func decodeJSONObject(t *testing.T, body []byte) map[string]any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("decode request body: %v", err)
	}
	return m
}

func assertNoInputLeak(t *testing.T, err error) {
	t.Helper()
	assertNoLeak(t, err)
	if err != nil && strings.Contains(err.Error(), inputMarker) {
		t.Errorf("error text leaks input text: %q", err.Error())
	}
}

// --- NewEmbeddingClient ---

func TestNewEmbeddingClient_Valid(t *testing.T) {
	tests := []struct {
		name           string
		baseURL        string
		model          string
		wantEndpoint   string
		wantDimensions bool
	}{
		{"empty base uses default", "", testEmbeddingModel, DefaultBaseURL + "/embeddings", true},
		{"trailing slash trimmed", "http://127.0.0.1:9/v1/", "text-embedding-3-large", "http://127.0.0.1:9/v1/embeddings", true},
		{"ollama base", "http://127.0.0.1:11434/v1", "bge-m3", "http://127.0.0.1:11434/v1/embeddings", false},
		{"vllm model name", "https://vllm.local/v1", "BAAI/bge-m3", "https://vllm.local/v1/embeddings", false},
		{"ada has no dimensions", "", "text-embedding-ada-002", DefaultBaseURL + "/embeddings", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := NewEmbeddingClient(tt.baseURL, "  "+testAPIKey+"  ", " "+tt.model+" ", 1024, 2*time.Second)
			if err != nil {
				t.Fatalf("NewEmbeddingClient: %v", err)
			}
			if c.endpoint != tt.wantEndpoint {
				t.Errorf("endpoint = %q, want %q", c.endpoint, tt.wantEndpoint)
			}
			if c.apiKey != testAPIKey || c.model != tt.model {
				t.Errorf("key/model not trimmed: model=%q", c.model)
			}
			if c.dimensions != 1024 {
				t.Errorf("dimensions = %d, want 1024", c.dimensions)
			}
			if c.sendDimensions != tt.wantDimensions {
				t.Errorf("sendDimensions = %v, want %v", c.sendDimensions, tt.wantDimensions)
			}
			if c.httpClient.Timeout != 2*time.Second {
				t.Errorf("http timeout = %s, want 2s", c.httpClient.Timeout)
			}
		})
	}
}

func TestNewEmbeddingClient_InvalidArguments(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		apiKey  string
		model   string
		dims    int
		timeout time.Duration
	}{
		{"empty key", "", "", testEmbeddingModel, 1536, time.Second},
		{"blank key", "", "  ", testEmbeddingModel, 1536, time.Second},
		{"empty model", "", testAPIKey, "", 1536, time.Second},
		{"blank model", "", testAPIKey, " \t", 1536, time.Second},
		{"zero dimensions", "", testAPIKey, testEmbeddingModel, 0, time.Second},
		{"negative dimensions", "", testAPIKey, testEmbeddingModel, -1, time.Second},
		{"too many dimensions", "", testAPIKey, testEmbeddingModel, MaxEmbeddingDimensions + 1, time.Second},
		{"zero timeout", "", testAPIKey, testEmbeddingModel, 1536, 0},
		{"negative timeout", "", testAPIKey, testEmbeddingModel, 1536, -time.Second},
		{"unsupported scheme", "ftp://llm.local/v1", testAPIKey, testEmbeddingModel, 1536, time.Second},
		{"no host", "http:///v1", testAPIKey, testEmbeddingModel, 1536, time.Second},
		{"unparsable", "http://[::1", testAPIKey, testEmbeddingModel, 1536, time.Second},
		{"credentials in URL", "http://user:" + testAPIKey + "@llm.local/v1", testAPIKey, testEmbeddingModel, 1536, time.Second},
		{"query in URL", "http://llm.local/v1?key=" + testAPIKey, testAPIKey, testEmbeddingModel, 1536, time.Second},
		{"fragment in URL", "http://llm.local/v1#frag", testAPIKey, testEmbeddingModel, 1536, time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := NewEmbeddingClient(tt.baseURL, tt.apiKey, tt.model, tt.dims, tt.timeout)
			if err == nil {
				t.Fatal("NewEmbeddingClient succeeded, want error")
			}
			if c != nil {
				t.Error("NewEmbeddingClient returned non-nil client with error")
			}
			if strings.Contains(err.Error(), testAPIKey) {
				t.Errorf("error text leaks API key: %q", err.Error())
			}
		})
	}
}

// --- Запрос ---

func TestEmbed_RequestFormatWithDimensions(t *testing.T) {
	s := newStubServer(t, respondWith(http.StatusOK, embeddingsBody(t,
		datum(0, testVector(1, testEmbeddingDims)), datum(1, testVector(2, testEmbeddingDims))), nil))
	c := newTestEmbeddingClient(t, s.srv.URL+"/v1/", testEmbeddingModel, testEmbeddingDims, testTimeout)

	if _, err := c.Embed(context.Background(), []string{"договор", "оплата"}); err != nil {
		t.Fatalf("Embed: %v", err)
	}
	req := s.lastRequest(t)
	if req.Method != http.MethodPost {
		t.Errorf("method = %q, want POST", req.Method)
	}
	if req.Path != "/v1/embeddings" {
		t.Errorf("path = %q, want /v1/embeddings", req.Path)
	}
	if req.Authorization != "Bearer "+testAPIKey {
		t.Error("Authorization header is not \"Bearer <key>\"")
	}
	if !strings.HasPrefix(req.ContentType, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", req.ContentType)
	}
	if req.Accept != "application/json" {
		t.Errorf("Accept = %q, want application/json", req.Accept)
	}
	got := decodeJSONObject(t, req.Body)
	want := map[string]any{
		"model":           testEmbeddingModel,
		"input":           []any{"договор", "оплата"},
		"encoding_format": "float",
		"dimensions":      json.Number(strconv.Itoa(testEmbeddingDims)),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("request body = %v, want %v", got, want)
	}
}

// RFC 09: dimensions передаётся только моделям text-embedding-3-*; vLLM отклоняет его для bge-m3.
func TestEmbed_DimensionsOnlyForTextEmbedding3(t *testing.T) {
	tests := []struct {
		model          string
		wantDimensions bool
	}{
		{"text-embedding-3-small", true},
		{"text-embedding-3-large", true},
		{"bge-m3", false},
		{"BAAI/bge-m3", false},
		{"text-embedding-ada-002", false},
		{"nomic-embed-text", false},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			s := newStubServer(t, respondWith(http.StatusOK, embeddingsBody(t, datum(0, testVector(1, 3))), nil))
			c := newTestEmbeddingClient(t, s.srv.URL, tt.model, 3, testTimeout)

			if _, err := c.Embed(context.Background(), []string{"текст"}); err != nil {
				t.Fatalf("Embed: %v", err)
			}
			body := decodeJSONObject(t, s.lastRequest(t).Body)
			dims, present := body["dimensions"]
			if present != tt.wantDimensions {
				t.Fatalf("dimensions present = %v, want %v (body: %v)", present, tt.wantDimensions, body)
			}
			if present && dims != json.Number("3") {
				t.Errorf("dimensions = %v, want 3", dims)
			}
			if body["model"] != tt.model || body["encoding_format"] != "float" {
				t.Errorf("model/encoding_format = %v/%v", body["model"], body["encoding_format"])
			}
		})
	}
}

func TestEmbed_OrdersVectorsByIndex(t *testing.T) {
	v0, v1, v2 := testVector(10, testEmbeddingDims), testVector(20, testEmbeddingDims), testVector(30, testEmbeddingDims)
	s := newStubServer(t, respondWith(http.StatusOK, embeddingsBody(t, datum(2, v2), datum(0, v0), datum(1, v1)), nil))
	c := newTestEmbeddingClient(t, s.srv.URL, testEmbeddingModel, testEmbeddingDims, testTimeout)

	got, err := c.Embed(context.Background(), []string{"a", "b", "c"})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	want := [][]float32{v0, v1, v2}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("vectors = %v, want %v", got, want)
	}
}

func TestEmbed_EmptyInputNoRequest(t *testing.T) {
	s := newStubServer(t, respondWith(http.StatusOK, embeddingsBody(t), nil))
	c := newTestEmbeddingClient(t, s.srv.URL, testEmbeddingModel, testEmbeddingDims, testTimeout)

	for _, in := range [][]string{nil, {}} {
		got, err := c.Embed(context.Background(), in)
		if err != nil {
			t.Fatalf("Embed(%v): %v", in, err)
		}
		if got == nil || len(got) != 0 {
			t.Errorf("Embed(%v) = %v, want empty non-nil slice", in, got)
		}
	}
	if n := s.calls.Load(); n != 0 {
		t.Errorf("provider called %d times, want 0", n)
	}
}

func TestEmbed_BlankInputIsValidationWithoutRequest(t *testing.T) {
	s := newStubServer(t, respondWith(http.StatusOK, embeddingsBody(t), nil))
	c := newTestEmbeddingClient(t, s.srv.URL, testEmbeddingModel, testEmbeddingDims, testTimeout)

	for _, in := range [][]string{{""}, {inputMarker, " \n\t "}} {
		got, err := c.Embed(context.Background(), in)
		if got != nil {
			t.Error("result must be nil on error")
		}
		if !errors.Is(err, domain.ErrValidation) {
			t.Errorf("Embed(%q) err = %v, want ErrValidation", in, err)
		}
		assertNoInputLeak(t, err)
	}
	if n := s.calls.Load(); n != 0 {
		t.Errorf("provider called %d times, want 0", n)
	}
}

func TestEmbed_ProtectsDocumentsAndQueriesIndependently(t *testing.T) {
	const message = "Меня зовут Анна Котова, ООО «Океаника», @auditlead. Договор № ZX-71492. Анна Котова ждёт ZX-71492. Почта alfa@example.test, телефон +7 999 123-45-67"
	const plain = "  Океаника\n2026-12-27, возврат 7320 рублей  "
	s := newStubServer(t, respondWith(http.StatusOK, embeddingsBody(t,
		datum(0, testVector(1, 2)), datum(1, testVector(2, 2))), nil))
	c := newTestEmbeddingClient(t, s.srv.URL, "bge-m3", 2, testTimeout)
	texts := []string{message, plain}
	if _, err := c.Embed(t.Context(), texts); err != nil {
		t.Fatal(err)
	}
	var sent embeddingRequest
	if err := json.Unmarshal(s.lastRequest(t).Body, &sent); err != nil {
		t.Fatal(err)
	}
	if texts[0] != message || texts[1] != plain || len(sent.Input) != 2 || sent.Input[1] != strings.TrimSpace(plain) {
		t.Fatal("input mutated or masking crossed a document boundary")
	}
	for _, raw := range []string{"Анна", "Котова", "Океаника", "auditlead", "ZX-71492", "alfa", "999", "PS_"} {
		if strings.Contains(sent.Input[0], raw) {
			t.Fatal("embedding input contains sensitive data or a random token")
		}
	}
	if sent.Input[0] != "Меня зовут [PERSON], ООО «[ORG]», [TELEGRAM]. Договор № [CONTRACT]. [PERSON] ждёт [CONTRACT]. Почта [EMAIL], телефон [PHONE]" {
		t.Error("expected stable placeholders including repeats")
	}
	q := newStubServer(t, respondWith(http.StatusOK, embeddingsBody(t, datum(0, testVector(1, 2))), nil))
	client := newTestEmbeddingClient(t, q.srv.URL, "bge-m3", 2, testTimeout)
	if _, err := client.Embed(t.Context(), []string{message}); err != nil {
		t.Fatal(err)
	}
	var query embeddingRequest
	if err := json.Unmarshal(q.lastRequest(t).Body, &query); err != nil {
		t.Fatal(err)
	}
	if len(query.Input) != 1 || query.Input[0] != sent.Input[0] {
		t.Error("query and document have different protected representations")
	}
}

func TestEmbed_TypedNERKeepsDocumentsIndependent(t *testing.T) {
	s := newStubServer(t, respondWith(http.StatusOK, embeddingsBody(t,
		datum(0, testVector(1, 2)), datum(1, testVector(2, 2))), nil))
	c := newTestEmbeddingClient(t, s.srv.URL, "bge-m3", 2, testTimeout)
	calls := 0
	c.SetRecognizer(assistantRecognizer(func(_ context.Context, texts []string) ([][]Entity, error) {
		calls++
		out := make([][]Entity, len(texts))
		out[0] = []Entity{{End: len("Тула"), Kind: "LOCATION"}}
		return out, nil
	}))
	if _, err := c.Embed(t.Context(), []string{"Тула и Тула", "Тула"}); err != nil {
		t.Fatal(err)
	}
	var sent embeddingRequest
	if err := json.Unmarshal(s.lastRequest(t).Body, &sent); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || !reflect.DeepEqual(sent.Input, []string{"[LOCATION] и [LOCATION]", "Тула"}) {
		t.Errorf("calls=%d protected=%q", calls, sent.Input)
	}
	if hidden, err := c.EmbeddingQueryRedacted(t.Context(), "Тула"); err != nil || !hidden {
		t.Errorf("entity-only search should be redacted: %v, %v", hidden, err)
	}
}

func TestEmbed_ProtectsBeforeTruncationAndFailsClosed(t *testing.T) {
	s := newStubServer(t, respondWith(http.StatusOK, embeddingsBody(t, datum(0, testVector(1, 2))), nil))
	c := newTestEmbeddingClient(t, s.srv.URL, "bge-m3", 2, testTimeout)
	prefix := strings.Repeat("я", MaxEmbeddingInputRunes-10) + " "
	if _, err := c.Embed(t.Context(), []string{prefix + "confidential@example.test"}); err != nil {
		t.Fatal(err)
	}
	var sent embeddingRequest
	if err := json.Unmarshal(s.lastRequest(t).Body, &sent); err != nil {
		t.Fatal(err)
	}
	if len(sent.Input) != 1 || sent.Input[0] != prefix+"[EMAIL]" {
		t.Error("truncation exposed part of an email address")
	}
	tooLarge := inputMarker + strings.Repeat("a", maxPseudonymisationInputBytes)
	if _, err := c.Embed(t.Context(), []string{"first", tooLarge}); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatalf("expected unavailable, got %v", err)
	} else {
		assertNoInputLeak(t, err)
	}
	if s.calls.Load() != 1 {
		t.Error("oversized batch must not be sent")
	}
}

func TestEmbedQuerySinglePass(t *testing.T) {
	want := testVector(1, 2)
	s := newStubServer(t, respondWith(http.StatusOK, embeddingsBody(t, datum(0, want)), nil))
	c := newTestEmbeddingClient(t, s.srv.URL, "bge-m3", 2, testTimeout)
	calls := 0
	c.SetRecognizer(assistantRecognizer(func(_ context.Context, texts []string) ([][]Entity, error) {
		calls++
		if len(texts) != 1 || !strings.HasPrefix(texts[0], "Тула") {
			t.Fatal("expected one original query")
		}
		return [][]Entity{{{End: len("Тула"), Kind: "LOCATION"}}}, nil
	}))
	vector, hidden, err := c.EmbedQuery(t.Context(), "Тула!")
	if err != nil || !hidden || vector != nil || calls != 1 || s.calls.Load() != 0 {
		t.Fatalf("entity only: hidden=%v, NER=%d, provider=%d, err=%v", hidden, calls, s.calls.Load(), err)
	}
	vector, hidden, err = c.EmbedQuery(t.Context(), "Тула доставка")
	if err != nil || hidden || !reflect.DeepEqual(vector, want) || calls != 2 || s.calls.Load() != 1 {
		t.Fatalf("mixed query: hidden=%v, NER=%d, provider=%d, err=%v", hidden, calls, s.calls.Load(), err)
	}
	var sent embeddingRequest
	if err := json.Unmarshal(s.lastRequest(t).Body, &sent); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sent.Input, []string{"[LOCATION] доставка"}) {
		t.Error("expected protected query")
	}
}

func TestEmbeddingQueryRedacted(t *testing.T) {
	s := newStubServer(t, respondWith(http.StatusOK, embeddingsBody(t), nil))
	c := newTestEmbeddingClient(t, s.srv.URL, "bge-m3", 2, testTimeout)
	for query, want := range map[string]bool{
		"user@example.test":              true,
		"+7 999 123-45-67":               true,
		"(@auditlead)":                   true,
		"@auditlead, user@example.test!": true,
		"возврат user@example.test":      false,
		"@auditlead 7320":                false,
		"поиск":                          false,
		"?!":                             false,
	} {
		if got, err := c.EmbeddingQueryRedacted(t.Context(), query); err != nil || got != want {
			t.Errorf("EmbeddingQueryRedacted(%q) = %v, %v; want %v", query, got, err, want)
		}
	}
	if s.calls.Load() != 0 {
		t.Error("redaction check should not call the provider")
	}
}

func TestEmbed_TruncatesLongInputsByRunes(t *testing.T) {
	long := strings.Repeat("я", MaxEmbeddingInputRunes+500) // 2 байта на символ: обрезка по байтам испортила бы UTF-8
	exact := strings.Repeat("ё", MaxEmbeddingInputRunes)
	s := newStubServer(t, respondWith(http.StatusOK, embeddingsBody(t,
		datum(0, testVector(1, 2)), datum(1, testVector(2, 2)), datum(2, testVector(3, 2))), nil))
	c := newTestEmbeddingClient(t, s.srv.URL, "bge-m3", 2, testTimeout)

	if _, err := c.Embed(context.Background(), []string{long, "  короткий  ", exact}); err != nil {
		t.Fatalf("Embed: %v", err)
	}
	var sent embeddingRequest
	if err := json.Unmarshal(s.lastRequest(t).Body, &sent); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	if len(sent.Input) != 3 {
		t.Fatalf("input count = %d, want 3", len(sent.Input))
	}
	if !utf8.ValidString(sent.Input[0]) || utf8.RuneCountInString(sent.Input[0]) != MaxEmbeddingInputRunes {
		t.Errorf("long input: %d runes (valid UTF-8: %v), want %d", utf8.RuneCountInString(sent.Input[0]), utf8.ValidString(sent.Input[0]), MaxEmbeddingInputRunes)
	}
	if sent.Input[0] != long[:len("я")*MaxEmbeddingInputRunes] {
		t.Error("long input must keep its first runes")
	}
	if sent.Input[1] != "короткий" {
		t.Errorf("short input = %q, want trimmed %q", sent.Input[1], "короткий")
	}
	if sent.Input[2] != exact {
		t.Error("input of exactly the limit must not be changed")
	}
}

func TestEmbed_SparseVector(t *testing.T) {
	want := []float32{0, 0, -1, 0}
	s := newStubServer(t, respondWith(http.StatusOK, embeddingsBody(t, datum(0, want)), nil))
	c := newTestEmbeddingClient(t, s.srv.URL, testEmbeddingModel, len(want), testTimeout)
	got, err := c.Embed(context.Background(), []string{"текст"})
	if err != nil || !reflect.DeepEqual(got, [][]float32{want}) {
		t.Fatalf("sparse vector: got %v, err %v", got, err)
	}
}

// --- Невалидный ответ → ErrBadGateway (RFC 09: неверная длина вектора → 502) ---

func TestEmbed_InvalidResponseIsBadGateway(t *testing.T) {
	good := func(seed int) []float32 { return testVector(seed, testEmbeddingDims) }
	tests := []struct {
		name string
		body string
	}{
		{"fewer vectors", embeddingsBody(t, datum(0, good(1)))},
		{"more vectors", embeddingsBody(t, datum(0, good(1)), datum(1, good(2)), datum(2, good(3)))},
		{"no data", `{"object":"list"}`},
		{"null data", `{"data":null}`},
		{"short vector", embeddingsBody(t, datum(0, good(1)), datum(1, testVector(2, testEmbeddingDims-1)))},
		{"long vector", embeddingsBody(t, datum(0, testVector(1, testEmbeddingDims+1)), datum(1, good(2)))},
		{"empty vector", embeddingsBody(t, datum(0, good(1)), datum(1, []float32{}))},
		{"zero vector", embeddingsBody(t, datum(0, good(1)), datum(1, make([]float32, testEmbeddingDims)))},
		{"null coordinate", `{"data":[{"index":0,"embedding":[1,2,3,4]},{"index":1,"embedding":[1,null,3,4]}]}`},
		{"null vector", `{"data":[{"index":0,"embedding":[1,2,3,4]},{"index":1,"embedding":null}]}`},
		{"duplicate index", embeddingsBody(t, datum(0, good(1)), datum(0, good(2)))},
		{"index out of range", embeddingsBody(t, datum(0, good(1)), datum(2, good(2)))},
		{"negative index", embeddingsBody(t, datum(-1, good(1)), datum(1, good(2)))},
		{"missing index", `{"data":[{"embedding":[1,2,3,4]},{"index":1,"embedding":[1,2,3,4]}]}`},
		{"base64 embedding", `{"data":[{"index":0,"embedding":"` + providerMarker + `"},{"index":1,"embedding":[1,2,3,4]}]}`},
		{"float32 overflow", `{"data":[{"index":0,"embedding":[1e39,2,3,4]},{"index":1,"embedding":[1,2,3,4]}]}`},
		{"not JSON", providerMarker + " " + testAPIKey},
		{"error object with 200", `{"error":{"message":"` + providerMarker + `"}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStubServer(t, respondWith(http.StatusOK, tt.body, nil))
			c := newTestEmbeddingClient(t, s.srv.URL, testEmbeddingModel, testEmbeddingDims, testTimeout)

			got, err := c.Embed(context.Background(), []string{inputMarker + " один", inputMarker + " два"})
			if got != nil {
				t.Error("result must be nil on error")
			}
			assertErrClass(t, err, errClass{badGateway: true})
			assertNoInputLeak(t, err)
		})
	}
}

func TestEmbed_OversizedResponseIsBadGateway(t *testing.T) {
	body := `{"data":[],"padding":"` + strings.Repeat("x", maxEmbeddingResponseBytes) + `"}`
	s := newStubServer(t, respondWith(http.StatusOK, body, nil))
	c := newTestEmbeddingClient(t, s.srv.URL, testEmbeddingModel, testEmbeddingDims, testTimeout)

	_, err := c.Embed(context.Background(), []string{"текст"})
	assertErrClass(t, err, errClass{badGateway: true})
	assertNoLeak(t, err)
}

// Ответ в пределах лимита размера, но больше общего maxResponseBytes клиента чата, разбирается.
func TestEmbed_LargeBatchWithinLimit(t *testing.T) {
	const batch, dims = 100, 1536
	data := make([]any, batch)
	texts := make([]string, batch)
	for i := range batch {
		vector := make([]float32, dims)
		for j := range vector {
			vector[j] = float32(i) + float32(j)/1024 - 0.123456
		}
		data[i] = datum(i, vector)
		texts[i] = "сообщение " + strconv.Itoa(i)
	}
	body := embeddingsBody(t, data...)
	if len(body) <= maxResponseBytes {
		t.Fatalf("test body is %d bytes, want more than %d", len(body), maxResponseBytes)
	}
	s := newStubServer(t, respondWith(http.StatusOK, body, nil))
	c := newTestEmbeddingClient(t, s.srv.URL, testEmbeddingModel, dims, testTimeout)

	got, err := c.Embed(context.Background(), texts)
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if len(got) != batch {
		t.Fatalf("vectors count = %d, want %d", len(got), batch)
	}
	for i, vector := range got {
		if len(vector) != dims || vector[0] != float32(i)-0.123456 {
			t.Fatalf("vector %d: len=%d first=%v", i, len(vector), vector[0])
		}
	}
}

// --- Классификация HTTP-статусов ---

func TestEmbed_StatusClasses(t *testing.T) {
	leaky := `{"error":{"message":"` + providerMarker + `","key":"` + testAPIKey + `"}}`
	tests := []struct {
		status int
		want   errClass
	}{
		{http.StatusTooManyRequests, errClass{unavailable: true, retryable: true}},
		{http.StatusInternalServerError, errClass{unavailable: true, retryable: true}},
		{http.StatusBadGateway, errClass{unavailable: true, retryable: true}},
		{http.StatusServiceUnavailable, errClass{unavailable: true, retryable: true}},
		{http.StatusBadRequest, errClass{badGateway: true}},
		{http.StatusUnauthorized, errClass{badGateway: true}},
		{http.StatusNotFound, errClass{badGateway: true}},
		{http.StatusRequestEntityTooLarge, errClass{badGateway: true}},
		{http.StatusNotModified, errClass{badGateway: true}},
	}
	for _, tt := range tests {
		t.Run(strconv.Itoa(tt.status), func(t *testing.T) {
			s := newStubServer(t, respondWith(tt.status, leaky, nil))
			c := newTestEmbeddingClient(t, s.srv.URL, testEmbeddingModel, testEmbeddingDims, testTimeout)

			got, err := c.Embed(context.Background(), []string{inputMarker})
			if got != nil {
				t.Error("result must be nil on error")
			}
			assertErrClass(t, err, tt.want)
			assertNoInputLeak(t, err)
			if n := s.calls.Load(); n != 1 {
				t.Errorf("provider called %d times, want 1 (client must not retry)", n)
			}
		})
	}
}

func TestEmbed_RedirectNotFollowed(t *testing.T) {
	target := newStubServer(t, respondWith(http.StatusOK, embeddingsBody(t, datum(0, testVector(1, testEmbeddingDims))), nil))
	s := newStubServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.srv.URL+"/v1/embeddings", http.StatusTemporaryRedirect)
	})
	c := newTestEmbeddingClient(t, s.srv.URL, testEmbeddingModel, testEmbeddingDims, testTimeout)

	_, err := c.Embed(context.Background(), []string{inputMarker})
	assertErrClass(t, err, errClass{badGateway: true})
	assertNoInputLeak(t, err)
	if n := target.calls.Load(); n != 0 {
		t.Errorf("redirect target called %d times, want 0 (request with key must not be forwarded)", n)
	}
}

// --- Таймауты, отмена и сетевые ошибки → ErrUnavailable (RFC 09) ---

func TestEmbed_ClientTimeoutIsUnavailable(t *testing.T) {
	for _, flush := range []bool{false, true} {
		t.Run("flush headers "+strconv.FormatBool(flush), func(t *testing.T) {
			s := newBlockingServer(t, flush)
			c := newTestEmbeddingClient(t, s.srv.URL, testEmbeddingModel, testEmbeddingDims, 50*time.Millisecond)

			got, err := c.Embed(context.Background(), []string{inputMarker})
			if got != nil {
				t.Error("result must be nil on error")
			}
			assertErrClass(t, err, errClass{unavailable: true})
			assertNoInputLeak(t, err)
		})
	}
}

func TestEmbed_ContextDeadlineIsUnavailable(t *testing.T) {
	s := newBlockingServer(t, false)
	c := newTestEmbeddingClient(t, s.srv.URL, testEmbeddingModel, testEmbeddingDims, testTimeout)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := c.Embed(ctx, []string{inputMarker})
	assertErrClass(t, err, errClass{unavailable: true})
	assertNoInputLeak(t, err)
}

func TestEmbed_ContextCanceledIsUnavailable(t *testing.T) {
	s := newStubServer(t, respondWith(http.StatusOK, embeddingsBody(t, datum(0, testVector(1, testEmbeddingDims))), nil))
	c := newTestEmbeddingClient(t, s.srv.URL, testEmbeddingModel, testEmbeddingDims, testTimeout)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.Embed(ctx, []string{inputMarker})
	assertErrClass(t, err, errClass{unavailable: true})
	assertNoInputLeak(t, err)
}

func TestEmbed_ConnectionRefusedIsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := srv.URL
	srv.Close() // адрес на loopback заведомо закрыт

	c := newTestEmbeddingClient(t, closedURL, testEmbeddingModel, testEmbeddingDims, 10*time.Second)
	_, err := c.Embed(context.Background(), []string{inputMarker})
	assertErrClass(t, err, errClass{unavailable: true, retryable: true})
	assertNoInputLeak(t, err)
}

func TestEmbed_BodyDroppedAfter2xxIsUnavailable(t *testing.T) {
	s := newStubServer(t, func(w http.ResponseWriter, _ *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("response writer does not support hijacking")
			return
		}
		conn, buf, err := hj.Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer conn.Close()
		_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 4096\r\n\r\n" +
			`{"data":[{"index":0,"embedding":[` + providerMarker)
		_ = buf.Flush()
	})
	c := newTestEmbeddingClient(t, s.srv.URL, testEmbeddingModel, testEmbeddingDims, testTimeout)

	_, err := c.Embed(context.Background(), []string{inputMarker})
	assertErrClass(t, err, errClass{unavailable: true})
	assertNoInputLeak(t, err)
}

// Большое тело ответа с ошибкой не попадает в текст ошибки.
func TestEmbed_ErrorBodyNotReturned(t *testing.T) {
	s := newStubServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, strings.Repeat(providerMarker, 10000))
	})
	c := newTestEmbeddingClient(t, s.srv.URL, testEmbeddingModel, testEmbeddingDims, testTimeout)

	_, err := c.Embed(context.Background(), []string{inputMarker})
	assertErrClass(t, err, errClass{badGateway: true})
	assertNoInputLeak(t, err)
}
