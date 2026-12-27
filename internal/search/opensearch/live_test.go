package opensearch

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

// Живые проверки адаптера на настоящем OpenSearch (RFC 09, «Ожидаемые проверки»).
// Включаются переменной TEST_OPENSEARCH_URL — адрес одноразового узла без аутентификации.
// Каждый тест создаёт индекс с уникальным префиксом и удаляет только его.

const (
	liveDims    = 4
	liveTimeout = 30 * time.Second

	liveCompany      = int64(7)
	liveOtherCompany = int64(8)
)

var liveDay = time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

type liveIndex struct {
	*Client
	url string
}

func newLiveIndex(t *testing.T, model string) *liveIndex {
	t.Helper()
	baseURL := os.Getenv("TEST_OPENSEARCH_URL")
	if baseURL == "" {
		t.Skip("set TEST_OPENSEARCH_URL to run OpenSearch integration tests")
	}
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatalf("random index prefix: %v", err)
	}
	c, err := New(Config{
		URL:            baseURL,
		IndexPrefix:    "rfc09_live_" + hex.EncodeToString(suffix),
		EmbeddingModel: model,
		Dimensions:     liveDims,
		Timeout:        liveTimeout,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	l := &liveIndex{Client: c, url: strings.TrimRight(baseURL, "/")}
	t.Cleanup(func() {
		if status, body := l.raw(t, http.MethodDelete, "", ""); status != http.StatusOK && status != http.StatusNotFound {
			t.Errorf("cleanup: delete index %s: status %d: %s", l.IndexName(), status, body)
		}
	})
	return l
}

// raw выполняет служебный запрос теста к собственному индексу (минуя Client).
func (l *liveIndex) raw(t *testing.T, method, suffix, body string) (int, []byte) {
	t.Helper()
	// Не t.Context(): он отменён к моменту t.Cleanup.
	ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, l.url+"/"+l.IndexName()+suffix, bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatalf("%s %s: %v", method, suffix, err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, suffix, err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s: read body: %v", method, suffix, err)
	}
	return resp.StatusCode, out
}

func (l *liveIndex) ensure(t *testing.T) {
	t.Helper()
	if err := l.EnsureIndex(t.Context()); err != nil {
		t.Fatalf("EnsureIndex: %v", err)
	}
}

// index записывает документы и делает их видимыми для поиска.
func (l *liveIndex) index(t *testing.T, docs ...domain.SearchDocument) {
	t.Helper()
	if err := l.IndexDocuments(t.Context(), docs); err != nil {
		t.Fatalf("IndexDocuments: %v", err)
	}
	if status, body := l.raw(t, http.MethodPost, "/_refresh", ""); status != http.StatusOK {
		t.Fatalf("refresh: status %d: %s", status, body)
	}
}

func (l *liveIndex) count(t *testing.T) int {
	t.Helper()
	status, body := l.raw(t, http.MethodGet, "/_count", "")
	var resp struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(body, &resp); status != http.StatusOK || err != nil {
		t.Fatalf("count: status %d, err %v: %s", status, err, body)
	}
	return resp.Count
}

func (l *liveIndex) fulltext(t *testing.T, query string, f domain.MessageSearchFilter, k int) []int64 {
	t.Helper()
	hits, err := l.SearchFulltext(t.Context(), query, f, k)
	if err != nil {
		t.Fatalf("SearchFulltext: %v", err)
	}
	return liveIDs(t, hits)
}

func (l *liveIndex) vector(t *testing.T, vector []float32, f domain.MessageSearchFilter, k int) []int64 {
	t.Helper()
	hits, err := l.SearchVector(t.Context(), vector, f, k)
	if err != nil {
		t.Fatalf("SearchVector: %v", err)
	}
	return liveIDs(t, hits)
}

// liveIDs возвращает ID хитов в порядке выдачи и проверяет, что score не возрастает.
func liveIDs(t *testing.T, hits []domain.SearchHit) []int64 {
	t.Helper()
	ids := make([]int64, 0, len(hits))
	for i, h := range hits {
		if h.Score <= 0 || (i > 0 && h.Score > hits[i-1].Score) {
			t.Errorf("hit %d (message %d): score %v is not positive and non-increasing", i, h.MessageID, h.Score)
		}
		ids = append(ids, h.MessageID)
	}
	return ids
}

// assertIDSet сравнивает ID без учёта порядка; повторы считаются ошибкой.
func assertIDSet(t *testing.T, what string, got []int64, want ...int64) {
	t.Helper()
	g, w := slices.Clone(got), slices.Clone(want)
	slices.Sort(g)
	slices.Sort(w)
	if !slices.Equal(g, w) {
		t.Errorf("%s: message IDs = %v, want %v", what, g, w)
	}
}

func liveDoc(id, companyID, accountID, chatID int64, text string, vector []float32) domain.SearchDocument {
	return domain.SearchDocument{
		MessageID: id, CompanyID: companyID, AccountID: accountID, ChatID: chatID,
		SentAt: liveDay, Text: text, Embedding: vector,
	}
}

func TestLiveHyphenatedIdentifier(t *testing.T) {
	l := newLiveIndex(t, "")
	l.ensure(t)
	l.index(t,
		liveDoc(1, liveCompany, 1, 1, "Заказ W3-ALFA", nil),
		liveDoc(2, liveCompany, 2, 2, "Заказ W3-BETA", nil),
		liveDoc(3, liveCompany, 3, 3, "Метка W3-PRIVATE", nil),
		liveDoc(4, liveCompany, 4, 4, "BETA W3", nil),
		liveDoc(5, liveOtherCompany, 5, 5, "W3-BETA", nil),
	)
	filter := domain.MessageSearchFilter{CompanyID: liveCompany}
	assertIDSet(t, "identifier", l.fulltext(t, "W3-BETA", filter, 10), 2)
	assertIDSet(t, "unknown identifier", l.fulltext(t, "W3-NONE", filter, 10))
	filter.AccountIDs = []int64{1}
	assertIDSet(t, "unrelated account", l.fulltext(t, "W3-BETA", filter, 10))
}

// assertMapping проверяет маппинг и настройки индекса по RFC 09 («Индекс OpenSearch»).
func (l *liveIndex) assertMapping(t *testing.T) {
	t.Helper()
	status, body := l.raw(t, http.MethodGet, "", "")
	if status != http.StatusOK {
		t.Fatalf("get index: status %d: %s", status, body)
	}
	type property struct {
		Type      string `json:"type"`
		Analyzer  string `json:"analyzer"`
		Dimension int    `json:"dimension"`
		Method    struct {
			Name      string `json:"name"`
			Engine    string `json:"engine"`
			SpaceType string `json:"space_type"`
		} `json:"method"`
	}
	var parsed map[string]struct {
		Mappings struct {
			Dynamic    string              `json:"dynamic"`
			Properties map[string]property `json:"properties"`
		} `json:"mappings"`
		Settings struct {
			Index struct {
				KNN string `json:"knn"`
			} `json:"index"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("decode index: %v: %s", err, body)
	}
	got, ok := parsed[l.IndexName()]
	if !ok {
		t.Fatalf("index %s is missing in response: %s", l.IndexName(), body)
	}
	if got.Mappings.Dynamic != "strict" {
		t.Errorf("dynamic = %q, want strict", got.Mappings.Dynamic)
	}
	if got.Settings.Index.KNN != "true" {
		t.Errorf("index.knn = %q, want true", got.Settings.Index.KNN)
	}
	want := map[string]string{
		"message_id": "long", "company_id": "long", "account_id": "long", "chat_id": "long",
		"sent_at": "date", "text": "text",
	}
	if l.VectorsEnabled() {
		want["embedding"] = "knn_vector"
	}
	props := got.Mappings.Properties
	if len(props) != len(want) {
		t.Errorf("mapping has %d fields, want %d: %+v", len(props), len(want), props)
	}
	for name, typ := range want {
		if props[name].Type != typ {
			t.Errorf("field %s: type = %q, want %q", name, props[name].Type, typ)
		}
	}
	if props["text"].Analyzer != "russian" {
		t.Errorf("text analyzer = %q, want russian", props["text"].Analyzer)
	}
	if l.VectorsEnabled() {
		emb := props["embedding"]
		if emb.Dimension != liveDims || emb.Method.Name != "hnsw" || emb.Method.Engine != "lucene" || emb.Method.SpaceType != "cosinesimil" {
			t.Errorf("embedding mapping = %+v, want dimension %d, hnsw/lucene/cosinesimil", emb, liveDims)
		}
	}
}

func TestLive_EnsureIndexMapping(t *testing.T) {
	for _, tt := range []struct{ name, model, suffix string }{
		{"vectors", "bge-m3", "-bge-m3-4"},
		{"text only", "", "-text"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			l := newLiveIndex(t, tt.model)
			if !strings.HasSuffix(l.IndexName(), tt.suffix) {
				t.Fatalf("index name = %q, want suffix %q", l.IndexName(), tt.suffix)
			}
			l.ensure(t)
			l.assertMapping(t)

			// dynamic: strict — неизвестное поле отклоняется и не расширяет маппинг.
			if status, body := l.raw(t, http.MethodPost, "/_doc", `{"employee_id": 1}`); status != http.StatusBadRequest {
				t.Errorf("document with unknown field: status %d, want 400: %s", status, body)
			}

			// Повторный вызов успешен и не пересоздаёт индекс.
			l.index(t, liveDoc(1, liveCompany, 11, 21, "привет", nil))
			l.ensure(t)
			l.assertMapping(t)
			if n := l.count(t); n != 1 {
				t.Errorf("documents after repeated EnsureIndex = %d, want 1", n)
			}

			// Гонка двух экземпляров: PUT существующего индекса тоже успешен.
			if err := l.createIndex(t.Context()); err != nil {
				t.Errorf("createIndex on existing index: %v", err)
			}
		})
	}
}

// RFC 09, критерий 1: «договоры» находит «договору» и «договор».
func TestLive_RussianMorphology(t *testing.T) {
	for _, tt := range []struct{ name, model string }{{"vectors", "bge-m3"}, {"text only", ""}} {
		t.Run(tt.name, func(t *testing.T) {
			l := newLiveIndex(t, tt.model)
			l.ensure(t)
			l.index(t,
				liveDoc(1, liveCompany, 11, 21, "Есть вопрос по договору поставки", nil),
				liveDoc(2, liveCompany, 11, 21, "Пришлите, пожалуйста, договор", nil),
				liveDoc(3, liveCompany, 11, 22, "Добрый день! Когда будет доставка?", nil),
			)
			f := domain.MessageSearchFilter{CompanyID: liveCompany}
			assertIDSet(t, "договоры", l.fulltext(t, "договоры", f, 10), 1, 2)
			assertIDSet(t, "доставки", l.fulltext(t, "доставки", f, 10), 3)
			assertIDSet(t, "no match", l.fulltext(t, "вертолёт", f, 10))
		})
	}
}

// RFC 09, критерий 3: чужая компания и чужие аккаунты отсекаются до отбора топ-K.
func TestLive_AccessFiltersApplyBeforeTopK(t *testing.T) {
	const (
		k          = 5
		foreign    = 200 // документов в каждой чужой группе, заметно больше k
		ownAccount = int64(11)
		ownMany    = int64(12)
		colleague  = int64(13)
	)
	query := []float32{1, 0, 0, 0}
	l := newLiveIndex(t, "bge-m3")
	l.ensure(t)

	var docs []domain.SearchDocument
	accountOf, companyOf := map[int64]int64{}, map[int64]int64{}
	add := func(id, companyID, accountID int64, vector []float32) {
		docs = append(docs, liveDoc(id, companyID, accountID, accountID*10, "счёт на оплату", vector))
		accountOf[id], companyOf[id] = accountID, companyID
	}
	// Чужие документы почти совпадают с запросом. account_id чужой компании намеренно тот
	// же, что у своих: от утечки должен защищать именно фильтр company_id.
	for i := range int64(foreign) {
		near := []float32{1, float32(i) * 1e-5, 0, 0}
		add(1000+i, liveOtherCompany, ownAccount, near)
		add(2000+i, liveCompany, colleague, near)
	}
	// Своих документов меньше k: kNN может перебрать их точно.
	for i := range int64(3) {
		add(1+i, liveCompany, ownAccount, []float32{0.1, 1, float32(i) * 0.1, 0})
	}
	// Своих документов больше k: нужен обход графа с фильтром.
	for i := range int64(50) {
		add(100+i, liveCompany, ownMany, []float32{0.1, 0, 1, float32(i) * 0.01})
	}
	l.index(t, docs...)
	if n := l.count(t); n != len(docs) {
		t.Fatalf("indexed documents = %d, want %d", n, len(docs))
	}

	// Контроль: без фильтра аккаунтов ближайшие документы компании — чужого менеджера,
	// то есть пост-фильтрация топ-k вернула бы пустую выдачу.
	for _, id := range l.vector(t, query, domain.MessageSearchFilter{CompanyID: liveCompany}, k) {
		if accountOf[id] != colleague {
			t.Fatalf("test data: message %d of account %d is nearer than foreign documents", id, accountOf[id])
		}
	}

	search := map[string]func(t *testing.T, f domain.MessageSearchFilter) []int64{
		"fulltext": func(t *testing.T, f domain.MessageSearchFilter) []int64 {
			return l.fulltext(t, "счета", f, k)
		},
		"vector": func(t *testing.T, f domain.MessageSearchFilter) []int64 {
			return l.vector(t, query, f, k)
		},
	}
	tests := []struct {
		name     string
		accounts []int64
		want     int
	}{
		{"owner sees only own company", nil, k},
		{"manager with fewer documents than k", []int64{ownAccount}, 3},
		{"manager with more documents than k", []int64{ownMany}, k},
		{"manager with two accounts", []int64{ownAccount, ownMany}, k},
		{"manager with account without messages", []int64{99}, 0},
	}
	for mode, run := range search {
		t.Run(mode+"/personal chats excluded before top K", func(t *testing.T) {
			ids := run(t, domain.MessageSearchFilter{
				CompanyID:       liveCompany,
				ExcludedChatIDs: []int64{colleague * 10, ownMany * 10},
			})
			slices.Sort(ids)
			if !slices.Equal(ids, []int64{1, 2, 3}) {
				t.Fatalf("working hits = %v, want only [1 2 3]", ids)
			}
		})
		for _, tt := range tests {
			t.Run(mode+"/"+tt.name, func(t *testing.T) {
				ids := run(t, domain.MessageSearchFilter{CompanyID: liveCompany, AccountIDs: tt.accounts})
				if len(ids) != tt.want {
					t.Errorf("hits = %v, want %d documents", ids, tt.want)
				}
				for _, id := range ids {
					if companyOf[id] != liveCompany {
						t.Errorf("message %d of company %d leaked into results", id, companyOf[id])
					}
					if tt.accounts != nil && !slices.Contains(tt.accounts, accountOf[id]) {
						t.Errorf("message %d of account %d leaked into results", id, accountOf[id])
					}
				}
			})
		}
	}
}

func TestLive_ChatAndDateFilters(t *testing.T) {
	l := newLiveIndex(t, "bge-m3")
	l.ensure(t)
	from := time.Date(2026, 2, 27, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 2, 28, 0, 0, 0, 0, time.UTC)
	endOfTo := to.AddDate(0, 0, 1)
	at := func(id, chatID int64, sentAt time.Time) domain.SearchDocument {
		d := liveDoc(id, liveCompany, 11, chatID, "счёт на оплату", []float32{1, 0, 0, 0})
		d.SentAt = sentAt
		return d
	}
	l.index(t,
		at(1, 21, from.Add(-time.Millisecond)),
		at(2, 21, from),
		at(3, 22, from.Add(12*time.Hour)),
		// PostgreSQL хранит микросекунды, индекс — миллисекунды: последний миг дня остаётся в дне.
		at(4, 21, endOfTo.Add(-time.Microsecond)),
		at(5, 21, endOfTo),
		// Момент 2026-02-28 23:30 UTC, записанный в другом часовом поясе.
		at(6, 22, time.Date(2026, 3, 1, 2, 30, 0, 0, time.FixedZone("MSK", 3*60*60))),
	)
	tests := []struct {
		name   string
		filter domain.MessageSearchFilter
		want   []int64
	}{
		{"no extra filters", domain.MessageSearchFilter{}, []int64{1, 2, 3, 4, 5, 6}},
		{"chat", domain.MessageSearchFilter{ChatID: int64Ptr(22)}, []int64{3, 6}},
		{"from", domain.MessageSearchFilter{From: &from}, []int64{2, 3, 4, 5, 6}},
		{"to includes the whole day", domain.MessageSearchFilter{To: &to}, []int64{1, 2, 3, 4, 6}},
		{"from and to", domain.MessageSearchFilter{From: &from, To: &to}, []int64{2, 3, 4, 6}},
		{"single day", domain.MessageSearchFilter{From: &to, To: &to}, []int64{4, 6}},
		{"chat and dates", domain.MessageSearchFilter{ChatID: int64Ptr(21), From: &from, To: &to}, []int64{2, 4}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.filter.CompanyID = liveCompany
			assertIDSet(t, "fulltext", l.fulltext(t, "оплата", tt.filter, 10), tt.want...)
			assertIDSet(t, "vector", l.vector(t, []float32{1, 0, 0, 0}, tt.filter, 10), tt.want...)
		})
	}
}

// RFC 09: повторная индексация перезаписывает документ; документ без вектора находится
// полнотекстовым поиском и не мешает kNN.
func TestLive_UpsertAndDocumentWithoutVector(t *testing.T) {
	l := newLiveIndex(t, "bge-m3")
	l.ensure(t)
	f := domain.MessageSearchFilter{CompanyID: liveCompany}
	query := []float32{1, 0, 0, 0}

	// Сначала эмбеддинги недоступны: оба документа индексируются без вектора.
	l.index(t,
		liveDoc(1, liveCompany, 11, 21, "договор подписан", nil),
		liveDoc(2, liveCompany, 11, 21, "договор отправлен", nil),
	)
	assertIDSet(t, "fulltext without vectors", l.fulltext(t, "договоры", f, 10), 1, 2)
	assertIDSet(t, "vector without vectors", l.vector(t, query, f, 10))

	// Повтор события с вектором перезаписывает документ, а не создаёт второй.
	l.index(t, liveDoc(1, liveCompany, 11, 21, "договор подписан", []float32{1, 0, 0, 0}))
	if n := l.count(t); n != 2 {
		t.Errorf("documents after repeated indexing = %d, want 2", n)
	}
	assertIDSet(t, "fulltext after upsert", l.fulltext(t, "договоры", f, 10), 1, 2)
	assertIDSet(t, "vector after upsert", l.vector(t, query, f, 10), 1)

	// Смена содержимого того же message_id полностью заменяет прежний документ.
	l.index(t, liveDoc(1, liveCompany, 11, 21, "доставка завтра", []float32{0, 1, 0, 0}))
	if n := l.count(t); n != 2 {
		t.Errorf("documents after replacement = %d, want 2", n)
	}
	assertIDSet(t, "old text", l.fulltext(t, "договоры", f, 10), 2)
	assertIDSet(t, "new text", l.fulltext(t, "доставки", f, 10), 1)
}

// RFC 09, «Граничные случаи»: индекс удалили при работающем сервере.
func TestLive_DeletedIndexIsUnavailableUntilRecreated(t *testing.T) {
	l := newLiveIndex(t, "bge-m3")
	f := domain.MessageSearchFilter{CompanyID: liveCompany}
	query := []float32{1, 0, 0, 0}
	doc := liveDoc(1, liveCompany, 11, 21, "договор подписан", query)
	assertUnavailable := func(when string) {
		t.Helper()
		_, err := l.SearchFulltext(t.Context(), "договоры", f, 10)
		t.Logf("%s: fulltext: %v", when, err)
		assertClass(t, err, domain.ErrUnavailable)
		_, err = l.SearchVector(t.Context(), query, f, 10)
		t.Logf("%s: vector: %v", when, err)
		assertClass(t, err, domain.ErrUnavailable)
	}

	assertUnavailable("before creation")
	l.ensure(t)
	l.index(t, doc)
	assertIDSet(t, "fulltext", l.fulltext(t, "договоры", f, 10), 1)

	if status, body := l.raw(t, http.MethodDelete, "", ""); status != http.StatusOK {
		t.Fatalf("delete index: status %d: %s", status, body)
	}
	assertUnavailable("after deletion")

	l.ensure(t)
	l.index(t, doc)
	l.assertMapping(t)
	assertIDSet(t, "fulltext after recreation", l.fulltext(t, "договоры", f, 10), 1)
	assertIDSet(t, "vector after recreation", l.vector(t, query, f, 10), 1)
}
