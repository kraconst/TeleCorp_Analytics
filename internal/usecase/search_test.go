package usecase_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

const searchCompanyID int64 = 7

var errSearchUnexpected = errors.New("unexpected search call")

type searchFailCall struct {
	ids    []int64
	reason string
}

type searchRepoStub struct {
	personalIDs []int64
	personalErr error
	claimFn     func(ctx context.Context, limit int, lease time.Duration) ([]domain.SearchOutboxEvent, error)
	loadDocsFn  func(ctx context.Context, ids []int64) ([]domain.SearchDocument, error)
	completeFn  func(ctx context.Context, ids []int64) error
	failFn      func(ctx context.Context, ids []int64, reason string) error
	enqueueFn   func(ctx context.Context, companyID int64) (int64, error)
	loadItemsFn func(ctx context.Context, companyID int64, ids []int64) ([]domain.MessageSearchItem, error)
	fallbackFn  func(ctx context.Context, companyID int64, q domain.MessageSearchQuery) ([]domain.MessageSearchItem, error)

	claimCalls     int
	loadDocsCalls  int
	enqueueCalls   int
	loadItemsCalls int
	fallbackCalls  int
	loadItemsIDs   [][]int64
	fallbackQuery  []domain.MessageSearchQuery
	completed      [][]int64
	failed         []searchFailCall
}

func (s *searchRepoStub) ClaimOutboxBatch(ctx context.Context, limit int, lease time.Duration) ([]domain.SearchOutboxEvent, error) {
	s.claimCalls++
	if s.claimFn != nil {
		return s.claimFn(ctx, limit, lease)
	}
	return []domain.SearchOutboxEvent{}, nil
}

func (s *searchRepoStub) LoadSearchDocuments(ctx context.Context, ids []int64) ([]domain.SearchDocument, error) {
	s.loadDocsCalls++
	if s.loadDocsFn != nil {
		return s.loadDocsFn(ctx, ids)
	}
	return []domain.SearchDocument{}, nil
}

func (s *searchRepoStub) CompleteOutbox(ctx context.Context, ids []int64) error {
	s.completed = append(s.completed, slices.Clone(ids))
	if s.completeFn != nil {
		return s.completeFn(ctx, ids)
	}
	return nil
}

func (s *searchRepoStub) FailOutbox(ctx context.Context, ids []int64, reason string) error {
	s.failed = append(s.failed, searchFailCall{ids: slices.Clone(ids), reason: reason})
	if s.failFn != nil {
		return s.failFn(ctx, ids, reason)
	}
	return nil
}

func (s *searchRepoStub) EnqueueCompanyMessages(ctx context.Context, companyID int64) (int64, error) {
	s.enqueueCalls++
	if s.enqueueFn != nil {
		return s.enqueueFn(ctx, companyID)
	}
	return 0, errSearchUnexpected
}

func (s *searchRepoStub) ListPersonalChatIDs(_ context.Context, _ int64) ([]int64, error) {
	return s.personalIDs, s.personalErr
}

func (s *searchRepoStub) LoadMessagesForSearch(ctx context.Context, companyID int64, ids []int64) ([]domain.MessageSearchItem, error) {
	s.loadItemsCalls++
	s.loadItemsIDs = append(s.loadItemsIDs, slices.Clone(ids))
	if s.loadItemsFn != nil {
		return s.loadItemsFn(ctx, companyID, ids)
	}
	return nil, errSearchUnexpected
}

func (s *searchRepoStub) SearchMessagesFallback(ctx context.Context, companyID int64, q domain.MessageSearchQuery) ([]domain.MessageSearchItem, error) {
	s.fallbackCalls++
	s.fallbackQuery = append(s.fallbackQuery, q)
	if s.fallbackFn != nil {
		return s.fallbackFn(ctx, companyID, q)
	}
	return nil, errSearchUnexpected
}

type searchIndexStub struct {
	ensureFn   func(ctx context.Context) error
	indexFn    func(ctx context.Context, docs []domain.SearchDocument) error
	fulltextFn func(ctx context.Context, query string, f domain.MessageSearchFilter, k int) ([]domain.SearchHit, error)
	vectorFn   func(ctx context.Context, vector []float32, f domain.MessageSearchFilter, k int) ([]domain.SearchHit, error)

	ensureCalls   int
	fulltextCalls int
	vectorCalls   int
	indexed       [][]domain.SearchDocument
	filters       []domain.MessageSearchFilter
	ks            []int
}

func (s *searchIndexStub) EnsureIndex(ctx context.Context) error {
	s.ensureCalls++
	if s.ensureFn != nil {
		return s.ensureFn(ctx)
	}
	return nil
}

func (s *searchIndexStub) IndexDocuments(ctx context.Context, docs []domain.SearchDocument) error {
	s.indexed = append(s.indexed, slices.Clone(docs))
	if s.indexFn != nil {
		return s.indexFn(ctx, docs)
	}
	return nil
}

func (s *searchIndexStub) SearchFulltext(ctx context.Context, query string, f domain.MessageSearchFilter, k int) ([]domain.SearchHit, error) {
	s.fulltextCalls++
	s.filters = append(s.filters, f)
	s.ks = append(s.ks, k)
	if s.fulltextFn != nil {
		return s.fulltextFn(ctx, query, f, k)
	}
	return nil, errSearchUnexpected
}

func (s *searchIndexStub) SearchVector(ctx context.Context, vector []float32, f domain.MessageSearchFilter, k int) ([]domain.SearchHit, error) {
	s.vectorCalls++
	s.filters = append(s.filters, f)
	s.ks = append(s.ks, k)
	if s.vectorFn != nil {
		return s.vectorFn(ctx, vector, f, k)
	}
	return nil, errSearchUnexpected
}

type searchEmbedderStub struct {
	model        string
	redacted     bool
	redactionErr error
	embedFn      func(ctx context.Context, texts []string) ([][]float32, error)
	calls        int
	texts        [][]string
}

func (s *searchEmbedderStub) EmbeddingModel() string { return s.model }

func (s *searchEmbedderStub) EmbeddingQueryRedacted(context.Context, string) (bool, error) {
	return s.redacted, s.redactionErr
}

func (s *searchEmbedderStub) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	s.calls++
	s.texts = append(s.texts, slices.Clone(texts))
	if s.embedFn != nil {
		return s.embedFn(ctx, texts)
	}
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{float32(i + 1), 0.5}
	}
	return out, nil
}

type searchAccountsStub struct {
	byEmployee map[int64][]domain.Account
	err        error
	calls      []int64
}

func (s *searchAccountsStub) ListByEmployee(_ context.Context, companyID, employeeID int64) ([]domain.Account, error) {
	s.calls = append(s.calls, employeeID)
	if s.err != nil {
		return nil, s.err
	}
	accounts := make([]domain.Account, 0)
	for _, acc := range s.byEmployee[employeeID] {
		if acc.CompanyID == companyID {
			accounts = append(accounts, acc)
		}
	}
	return accounts, nil
}

type searchLogCall struct {
	companyID int64
	userID    int64
	chatIDs   []int64
}

type searchAccessLogStub struct {
	err   error
	calls []searchLogCall
}

func (s *searchAccessLogStub) RecordMessageSearch(_ context.Context, companyID, userID int64, chatIDs []int64) error {
	s.calls = append(s.calls, searchLogCall{companyID: companyID, userID: userID, chatIDs: slices.Clone(chatIDs)})
	return s.err
}

type searchFixture struct {
	logs     *searchAccessLogStub
	repo     *searchRepoStub
	accounts *searchAccountsStub
	index    *searchIndexStub
	embedder *searchEmbedderStub
}

// newSearchFixture: in the database messages 1..6 belong to account 101 (chat
// 501); the index returns full-text [1 2] and vector [3 1]; the PostgreSQL
// fallback returns [4 5].
func newSearchFixture(indexOn, embedderOn bool) *searchFixture {
	f := &searchFixture{
		logs: &searchAccessLogStub{},
		repo: &searchRepoStub{
			loadItemsFn: searchDB(
				searchRow(1, 101, 501, "первое"), searchRow(2, 101, 501, "второе"),
				searchRow(3, 101, 501, "третье"), searchRow(4, 101, 501, "четвёртое"),
				searchRow(5, 101, 501, "пятое"), searchRow(6, 101, 501, "шестое"),
			),
			fallbackFn: func(context.Context, int64, domain.MessageSearchQuery) ([]domain.MessageSearchItem, error) {
				return []domain.MessageSearchItem{searchRow(4, 101, 501, "четвёртое"), searchRow(5, 101, 501, "пятое")}, nil
			},
		},
		accounts: &searchAccountsStub{byEmployee: map[int64][]domain.Account{
			11: {{ID: 102, CompanyID: searchCompanyID, EmployeeID: 11}, {ID: 101, CompanyID: searchCompanyID, EmployeeID: 11}},
			12: {{ID: 201, CompanyID: searchCompanyID, EmployeeID: 12}},
		}},
	}
	if indexOn {
		f.index = &searchIndexStub{
			fulltextFn: func(context.Context, string, domain.MessageSearchFilter, int) ([]domain.SearchHit, error) {
				return searchHits(1, 2), nil
			},
			vectorFn: func(context.Context, []float32, domain.MessageSearchFilter, int) ([]domain.SearchHit, error) {
				return searchHits(3, 1), nil
			},
		}
	}
	if embedderOn {
		f.embedder = &searchEmbedderStub{}
	}
	return f
}

func (f *searchFixture) usecase() *usecase.SearchUsecase {
	var index usecase.MessageSearchIndex
	if f.index != nil {
		index = f.index
	}
	var embedder usecase.EmbeddingClient
	if f.embedder != nil {
		embedder = f.embedder
	}
	uc := usecase.NewSearchUsecase(f.repo, f.accounts, index, embedder)
	uc.SetAccessLogRepository(f.logs)
	return uc
}

func (f *searchFixture) embedCalls() int {
	if f.embedder == nil {
		return 0
	}
	return f.embedder.calls
}

func (f *searchFixture) indexCalls() (fulltext, vector int) {
	if f.index == nil {
		return 0, 0
	}
	return f.index.fulltextCalls, f.index.vectorCalls
}

func searchRow(messageID, accountID, chatID int64, text string) domain.MessageSearchItem {
	return domain.MessageSearchItem{
		ChatID:      chatID,
		MessageID:   messageID,
		AccountID:   accountID,
		ContactName: "Клиент",
		Snippet:     text,
		SentAt:      time.Date(2026, 12, 1, 10, 0, 0, 0, time.FixedZone("MSK", 3*60*60)),
	}
}

// searchDB returns the requested rows in reverse order, so tests prove that the
// usecase keeps the ranking order rather than the storage order.
func searchDB(rows ...domain.MessageSearchItem) func(context.Context, int64, []int64) ([]domain.MessageSearchItem, error) {
	return func(_ context.Context, _ int64, ids []int64) ([]domain.MessageSearchItem, error) {
		out := make([]domain.MessageSearchItem, 0, len(rows))
		for i := len(rows) - 1; i >= 0; i-- {
			if slices.Contains(ids, rows[i].MessageID) {
				out = append(out, rows[i])
			}
		}
		return out, nil
	}
}

func searchHits(ids ...int64) []domain.SearchHit {
	hits := make([]domain.SearchHit, len(ids))
	for i, id := range ids {
		hits[i] = domain.SearchHit{MessageID: id, Score: float64(len(ids) - i)}
	}
	return hits
}

func searchItemIDs(items []domain.MessageSearchItem) []int64 {
	ids := make([]int64, len(items))
	for i, item := range items {
		ids[i] = item.MessageID
	}
	return ids
}

func searchI64(v int64) *int64 { return &v }

func searchDay(t *testing.T, value string) *time.Time {
	t.Helper()
	day, err := time.Parse(time.DateOnly, value)
	if err != nil {
		t.Fatal(err)
	}
	return &day
}

func searchOwnerCtx(t *testing.T) context.Context {
	return domain.WithAuthClaims(t.Context(), domain.AuthClaims{UserID: 1, CompanyID: searchCompanyID, Role: domain.RoleOwner})
}

func searchManagerCtx(t *testing.T, employeeID int64) context.Context {
	return domain.WithAuthClaims(t.Context(), domain.AuthClaims{UserID: 2, CompanyID: searchCompanyID, Role: domain.RoleManager, EmployeeID: &employeeID})
}

func searchAlmostEqual(a, b float64) bool { return math.Abs(a-b) < 1e-12 }

func TestSearchValidation(t *testing.T) {
	longQuery := strings.Repeat("я", domain.MaxSearchQueryRunes+1)
	tests := []struct {
		name      string
		companyID int64
		query     domain.MessageSearchQuery
	}{
		{name: "company id", companyID: 0, query: domain.MessageSearchQuery{Query: "договор"}},
		{name: "empty query", companyID: searchCompanyID, query: domain.MessageSearchQuery{Query: ""}},
		{name: "blank query", companyID: searchCompanyID, query: domain.MessageSearchQuery{Query: " \t\n "}},
		{name: "query 501 runes", companyID: searchCompanyID, query: domain.MessageSearchQuery{Query: longQuery}},
		{name: "invalid utf8", companyID: searchCompanyID, query: domain.MessageSearchQuery{Query: "дог\xffовор"}},
		{name: "nul byte", companyID: searchCompanyID, query: domain.MessageSearchQuery{Query: "дог\x00овор"}},
		{name: "unknown mode", companyID: searchCompanyID, query: domain.MessageSearchQuery{Query: "договор", Mode: "elastic"}},
		{name: "postgres mode is response only", companyID: searchCompanyID, query: domain.MessageSearchQuery{Query: "договор", Mode: domain.SearchModePostgres}},
		{name: "zero account id", companyID: searchCompanyID, query: domain.MessageSearchQuery{Query: "договор", AccountID: searchI64(0)}},
		{name: "negative account id", companyID: searchCompanyID, query: domain.MessageSearchQuery{Query: "договор", AccountID: searchI64(-1)}},
		{name: "zero employee id", companyID: searchCompanyID, query: domain.MessageSearchQuery{Query: "договор", EmployeeID: searchI64(0)}},
		{name: "zero chat id", companyID: searchCompanyID, query: domain.MessageSearchQuery{Query: "договор", ChatID: searchI64(0)}},
		{name: "from after to", companyID: searchCompanyID, query: domain.MessageSearchQuery{Query: "договор", From: searchDay(t, "2026-12-02"), To: searchDay(t, "2026-12-01")}},
		{name: "negative limit", companyID: searchCompanyID, query: domain.MessageSearchQuery{Query: "договор", Limit: -1}},
		{name: "limit 51", companyID: searchCompanyID, query: domain.MessageSearchQuery{Query: "договор", Limit: domain.MaxSearchLimit + 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSearchFixture(true, true)
			_, err := f.usecase().Search(searchOwnerCtx(t), tt.companyID, tt.query)
			if !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("expected ErrValidation, got %v", err)
			}
			fulltext, vector := f.indexCalls()
			if fulltext+vector+f.embedCalls()+f.repo.loadItemsCalls+f.repo.fallbackCalls+len(f.accounts.calls) != 0 {
				t.Fatal("validation must happen before any backend or repository call")
			}
		})
	}

	t.Run("defaults and normalization", func(t *testing.T) {
		f := newSearchFixture(false, false)
		moscow := time.FixedZone("MSK", 3*60*60)
		from := time.Date(2026, 12, 1, 23, 30, 0, 0, moscow) // 20:30 UTC on Dec 1
		to := time.Date(2026, 12, 3, 1, 0, 0, 0, moscow)     // 22:00 UTC on Dec 2
		query := strings.Repeat("я", domain.MaxSearchQueryRunes)
		res, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{
			Query: "  " + query + "  ", From: &from, To: &to,
		})
		if err != nil {
			t.Fatalf("Search: %v", err)
		}
		if res.ModeUsed != domain.SearchModePostgres || !res.Degraded {
			t.Fatalf("mode = %s degraded = %v, want postgres degraded", res.ModeUsed, res.Degraded)
		}
		got := f.repo.fallbackQuery[0]
		if got.Query != query || got.Mode != domain.SearchModeAuto || got.Limit != domain.DefaultSearchLimit {
			t.Fatalf("normalized query = %q mode %q limit %d", got.Query, got.Mode, got.Limit)
		}
		wantFrom := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		wantTo := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
		if got.From == nil || !got.From.Equal(wantFrom) || got.From.Location() != time.UTC {
			t.Fatalf("from = %v, want %v", got.From, wantFrom)
		}
		if got.To == nil || !got.To.Equal(wantTo) || got.To.Location() != time.UTC {
			t.Fatalf("to = %v, want %v", got.To, wantTo)
		}
	})

	t.Run("max limit accepted", func(t *testing.T) {
		f := newSearchFixture(true, false)
		_, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: "договор", Limit: domain.MaxSearchLimit})
		if err != nil {
			t.Fatalf("Search: %v", err)
		}
	})
}

func TestSearchModeSelectionAndDegradation(t *testing.T) {
	backendDown := fmt.Errorf("%w: backend down", domain.ErrUnavailable)
	badResponse := fmt.Errorf("%w: malformed response", domain.ErrBadGateway)
	tests := []struct {
		name         string
		indexOn      bool
		embedderOn   bool
		mode         domain.SearchMode
		fulltextErr  error
		vectorErr    error
		embedErr     error
		wantErr      error
		wantMode     domain.SearchMode
		wantDegraded bool
		wantIDs      []int64
		wantFulltext int
		wantVector   int
		wantEmbed    int
		wantFallback int
	}{
		{name: "auto without index uses PostgreSQL", mode: domain.SearchModeAuto,
			wantMode: domain.SearchModePostgres, wantDegraded: true, wantIDs: []int64{4, 5}, wantFallback: 1},
		{name: "auto without index ignores embeddings", embedderOn: true, mode: domain.SearchModeAuto,
			wantMode: domain.SearchModePostgres, wantDegraded: true, wantIDs: []int64{4, 5}, wantFallback: 1},
		{name: "fulltext without index", embedderOn: true, mode: domain.SearchModeFulltext, wantErr: domain.ErrUnavailable},
		{name: "vector without index", embedderOn: true, mode: domain.SearchModeVector, wantErr: domain.ErrUnavailable},
		{name: "hybrid without index", embedderOn: true, mode: domain.SearchModeHybrid, wantErr: domain.ErrUnavailable},
		{name: "auto without embeddings uses fulltext", indexOn: true, mode: domain.SearchModeAuto,
			wantMode: domain.SearchModeFulltext, wantDegraded: true, wantIDs: []int64{1, 2}, wantFulltext: 1},
		{name: "explicit fulltext without embeddings", indexOn: true, mode: domain.SearchModeFulltext,
			wantMode: domain.SearchModeFulltext, wantIDs: []int64{1, 2}, wantFulltext: 1},
		{name: "vector without embeddings", indexOn: true, mode: domain.SearchModeVector, wantErr: domain.ErrUnavailable},
		{name: "hybrid without embeddings", indexOn: true, mode: domain.SearchModeHybrid, wantErr: domain.ErrUnavailable},
		{name: "auto with both backends is hybrid", indexOn: true, embedderOn: true, mode: domain.SearchModeAuto,
			wantMode: domain.SearchModeHybrid, wantIDs: []int64{3, 1, 2}, wantFulltext: 1, wantVector: 1, wantEmbed: 1},
		{name: "empty mode means auto", indexOn: true, embedderOn: true, mode: "",
			wantMode: domain.SearchModeHybrid, wantIDs: []int64{3, 1, 2}, wantFulltext: 1, wantVector: 1, wantEmbed: 1},
		{name: "explicit vector", indexOn: true, embedderOn: true, mode: domain.SearchModeVector,
			wantMode: domain.SearchModeVector, wantIDs: []int64{3, 1}, wantVector: 1, wantEmbed: 1},
		{name: "explicit hybrid", indexOn: true, embedderOn: true, mode: domain.SearchModeHybrid,
			wantMode: domain.SearchModeHybrid, wantIDs: []int64{3, 1, 2}, wantFulltext: 1, wantVector: 1, wantEmbed: 1},
		{name: "auto query embedding failure falls back to fulltext", indexOn: true, embedderOn: true, mode: domain.SearchModeAuto,
			embedErr: backendDown, wantMode: domain.SearchModeFulltext, wantDegraded: true, wantIDs: []int64{1, 2}, wantFulltext: 1, wantEmbed: 1},
		{name: "auto kNN failure falls back to fulltext", indexOn: true, embedderOn: true, mode: domain.SearchModeAuto,
			vectorErr: badResponse, wantMode: domain.SearchModeFulltext, wantDegraded: true, wantIDs: []int64{1, 2}, wantFulltext: 1, wantVector: 1, wantEmbed: 1},
		{name: "auto fulltext failure falls back to PostgreSQL", indexOn: true, embedderOn: true, mode: domain.SearchModeAuto,
			fulltextErr: backendDown, wantMode: domain.SearchModePostgres, wantDegraded: true, wantIDs: []int64{4, 5}, wantFulltext: 1, wantFallback: 1},
		{name: "auto fulltext bad response falls back to PostgreSQL", indexOn: true, mode: domain.SearchModeAuto,
			fulltextErr: badResponse, wantMode: domain.SearchModePostgres, wantDegraded: true, wantIDs: []int64{4, 5}, wantFulltext: 1, wantFallback: 1},
		{name: "explicit fulltext propagates bad gateway", indexOn: true, embedderOn: true, mode: domain.SearchModeFulltext,
			fulltextErr: badResponse, wantErr: domain.ErrBadGateway, wantFulltext: 1},
		{name: "explicit fulltext maps index timeout to unavailable", indexOn: true, mode: domain.SearchModeFulltext,
			fulltextErr: context.DeadlineExceeded, wantErr: domain.ErrUnavailable, wantFulltext: 1},
		{name: "explicit hybrid propagates fulltext failure", indexOn: true, embedderOn: true, mode: domain.SearchModeHybrid,
			fulltextErr: backendDown, wantErr: domain.ErrUnavailable, wantFulltext: 1},
		{name: "explicit hybrid propagates embedding failure", indexOn: true, embedderOn: true, mode: domain.SearchModeHybrid,
			embedErr: badResponse, wantErr: domain.ErrBadGateway, wantFulltext: 1, wantEmbed: 1},
		{name: "explicit vector propagates kNN failure", indexOn: true, embedderOn: true, mode: domain.SearchModeVector,
			vectorErr: backendDown, wantErr: domain.ErrUnavailable, wantVector: 1, wantEmbed: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSearchFixture(tt.indexOn, tt.embedderOn)
			if tt.fulltextErr != nil {
				f.index.fulltextFn = func(context.Context, string, domain.MessageSearchFilter, int) ([]domain.SearchHit, error) {
					return nil, tt.fulltextErr
				}
			}
			if tt.vectorErr != nil {
				f.index.vectorFn = func(context.Context, []float32, domain.MessageSearchFilter, int) ([]domain.SearchHit, error) {
					return nil, tt.vectorErr
				}
			}
			if tt.embedErr != nil {
				f.embedder.embedFn = func(context.Context, []string) ([][]float32, error) { return nil, tt.embedErr }
			}

			res, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: "договор", Mode: tt.mode})
			fulltext, vector := f.indexCalls()
			if fulltext != tt.wantFulltext || vector != tt.wantVector || f.embedCalls() != tt.wantEmbed || f.repo.fallbackCalls != tt.wantFallback {
				t.Fatalf("calls fulltext=%d vector=%d embed=%d fallback=%d, want %d %d %d %d",
					fulltext, vector, f.embedCalls(), f.repo.fallbackCalls, tt.wantFulltext, tt.wantVector, tt.wantEmbed, tt.wantFallback)
			}
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected %v, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Search: %v", err)
			}
			if res.ModeUsed != tt.wantMode || res.Degraded != tt.wantDegraded {
				t.Fatalf("mode = %s degraded = %v, want %s %v", res.ModeUsed, res.Degraded, tt.wantMode, tt.wantDegraded)
			}
			if got := searchItemIDs(res.Items); !slices.Equal(got, tt.wantIDs) {
				t.Fatalf("items = %v, want %v", got, tt.wantIDs)
			}
		})
	}
}

func TestSearchTypedNilBackendsAreDisabled(t *testing.T) {
	f := newSearchFixture(false, false)
	uc := usecase.NewSearchUsecase(f.repo, f.accounts, (*searchIndexStub)(nil), (*searchEmbedderStub)(nil))
	uc.SetAccessLogRepository(f.logs)
	res, err := uc.Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: "договор"})
	if err != nil || res.ModeUsed != domain.SearchModePostgres || !res.Degraded {
		t.Fatalf("auto with typed-nil backends = %+v, %v", res, err)
	}
	if _, err := uc.Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: "договор", Mode: domain.SearchModeFulltext}); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatalf("explicit fulltext with typed-nil index: %v", err)
	}
	if _, err := uc.Reindex(searchOwnerCtx(t), searchCompanyID); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatalf("reindex with typed-nil index: %v", err)
	}
}

func TestSearchQueryEmbeddingWithoutVectorIsBadGateway(t *testing.T) {
	f := newSearchFixture(true, true)
	f.embedder.embedFn = func(context.Context, []string) ([][]float32, error) { return [][]float32{}, nil }
	_, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: "договор", Mode: domain.SearchModeVector})
	if !errors.Is(err, domain.ErrBadGateway) || f.index.vectorCalls != 0 {
		t.Fatalf("vector search with empty embedding: err=%v vector calls=%d", err, f.index.vectorCalls)
	}

	res, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: "договор"})
	if err != nil || res.ModeUsed != domain.SearchModeFulltext || !res.Degraded {
		t.Fatalf("auto with empty embedding = %+v, %v", res, err)
	}
}

func TestSearchAutoDoesNotDegradeAfterCallerCancellation(t *testing.T) {
	f := newSearchFixture(true, true)
	ctx, cancel := context.WithCancel(searchOwnerCtx(t))
	defer cancel()
	f.index.fulltextFn = func(ctx context.Context, _ string, _ domain.MessageSearchFilter, _ int) ([]domain.SearchHit, error) {
		cancel()
		return nil, ctx.Err()
	}
	_, err := f.usecase().Search(ctx, searchCompanyID, domain.MessageSearchQuery{Query: "договор"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if f.repo.fallbackCalls != 0 || f.embedCalls() != 0 {
		t.Fatalf("canceled request must not fall back: fallback=%d embed=%d", f.repo.fallbackCalls, f.embedCalls())
	}
}

func TestSearchBackendCallsHaveTimeouts(t *testing.T) {
	f := newSearchFixture(true, true)
	checkDeadline := func(ctx context.Context, op string) {
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Errorf("%s: context has no deadline", op)
			return
		}
		if left := time.Until(deadline); left <= 0 || left > 5*time.Second {
			t.Errorf("%s: deadline in %v, want at most 5s", op, left)
		}
	}
	f.index.fulltextFn = func(ctx context.Context, _ string, _ domain.MessageSearchFilter, _ int) ([]domain.SearchHit, error) {
		checkDeadline(ctx, "full-text")
		return searchHits(1), nil
	}
	f.index.vectorFn = func(ctx context.Context, _ []float32, _ domain.MessageSearchFilter, _ int) ([]domain.SearchHit, error) {
		checkDeadline(ctx, "vector")
		return searchHits(2), nil
	}
	f.embedder.embedFn = func(ctx context.Context, texts []string) ([][]float32, error) {
		checkDeadline(ctx, "query embedding")
		if !slices.Equal(texts, []string{"договор"}) {
			t.Errorf("embedded texts = %q", texts)
		}
		return [][]float32{{0.1, 0.2}}, nil
	}
	if _, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: " договор "}); err != nil {
		t.Fatalf("Search: %v", err)
	}
}

func TestSearchHybridExactMatch(t *testing.T) {
	for _, tc := range []struct {
		name, query, other, exact string
	}{
		{"identifier in question", "где ТН-123?", "ТН-1234, АТН-123, ТН-123-А", "Накладная (тн-123) принята"},
		{"phrase after partial match", "номер заказа", "номер заказан", "номер заказан, вот НОМЕР ЗАКАЗА."},
		{"past snippet", "РАННИЙ ЗАЕЗД", "приезжайте раньше", strings.Repeat("я", domain.SearchSnippetRunes) + " ранний заезд"},
		{"only one bonus", "API-456", "API-456_2", "API-456 API-456"},
	} {
		for _, mode := range []domain.SearchMode{domain.SearchModeHybrid, domain.SearchModeAuto} {
			t.Run(tc.name+"/"+string(mode), func(t *testing.T) {
				f := newSearchFixture(true, true)
				f.repo.personalIDs = []int64{502}
				f.repo.loadItemsFn = searchDB(
					searchRow(1, 101, 502, tc.exact),
					searchRow(2, 101, 501, tc.exact),
					searchRow(3, 101, 501, tc.other),
				)
				// The answer is second in fulltext and absent from vector.
				res, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: tc.query, Mode: mode, Limit: 1})
				if err != nil || len(res.Items) != 1 || res.Items[0].MessageID != 2 || !searchAlmostEqual(res.Items[0].Score, 1+0.25/3) {
					t.Fatalf("expected exact allowed match before limit: %+v, %v", res, err)
				}
			})
		}
	}
}

func TestSearchHybridShortExactMatchWithoutBonus(t *testing.T) {
	f := newSearchFixture(true, true)
	f.embedder.model = "bge-m3"
	f.repo.loadItemsFn = searchDB(
		searchRow(1, 101, 501, "НДС20"),
		searchRow(2, 101, 502, "Цена с НДС"),
	)
	f.index.vectorFn = func(context.Context, []float32, domain.MessageSearchFilter, int) ([]domain.SearchHit, error) {
		return []domain.SearchHit{{MessageID: 1, Score: 0.5}}, nil
	}
	res, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: "ндс", Mode: domain.SearchModeHybrid})
	if err != nil || len(res.Items) != 1 || res.Items[0].MessageID != 2 || !searchAlmostEqual(res.Items[0].Score, 0.25/3) {
		t.Fatalf("expected only whole word outside vector top-k without RRF bonus: %+v, %v", res, err)
	}
}

type singlePassQueryStub struct {
	*searchEmbedderStub
	queries []string
}

func (s *singlePassQueryStub) EmbedQuery(_ context.Context, query string) ([]float32, bool, error) {
	s.queries = append(s.queries, query)
	if strings.HasPrefix(query, "@") {
		return nil, true, nil
	}
	return []float32{1, 0}, false, nil
}

func TestSearchSinglePassQueryAndTelegramUsername(t *testing.T) {
	f := newSearchFixture(true, true)
	f.embedder.redactionErr = domain.ErrUnavailable // legacy guard must not run
	client := &singlePassQueryStub{searchEmbedderStub: f.embedder}
	uc := usecase.NewSearchUsecase(f.repo, f.accounts, f.index, client)
	uc.SetAccessLogRepository(f.logs)
	f.index.fulltextFn = func(context.Context, string, domain.MessageSearchFilter, int) ([]domain.SearchHit, error) {
		return searchHits(1, 2, 3, 4, 5, 6), nil
	}
	f.repo.loadItemsFn = searchDB(
		searchRow(1, 101, 501, "other@auditlead.test"),
		searchRow(2, 101, 502, "@AuditLead/@sales_team"),
		searchRow(3, 101, 503, "@auditlead_backup"),
		searchRow(4, 101, 504, "@sales_team2"),
		searchRow(5, 101, 505, "@auditlead|@sales_team"),
		searchRow(6, 101, 506, "user+tag@sales_team.test"),
	)
	for _, query := range []string{"@auditlead", "@sales_team"} {
		res, err := uc.Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Mode: domain.SearchModeHybrid, Query: query})
		if err != nil || !slices.Equal(searchItemIDs(res.Items), []int64{2, 5}) || f.index.vectorCalls != 0 {
			t.Fatalf("%s: %+v vector calls=%d err=%v", query, res, f.index.vectorCalls, err)
		}
	}
	_, err := uc.Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Mode: domain.SearchModeVector, Query: "текст"})
	if err != nil || f.index.vectorCalls != 1 || f.embedCalls() != 0 || !slices.Equal(client.queries, []string{"@auditlead", "@sales_team", "текст"}) {
		t.Fatalf("queries=%v vector=%d embed=%d err=%v", client.queries, f.index.vectorCalls, f.embedCalls(), err)
	}
}

func TestSearchRedactedContact(t *testing.T) {
	for _, mode := range []domain.SearchMode{domain.SearchModeVector, domain.SearchModeHybrid, domain.SearchModeAuto} {
		t.Run(string(mode), func(t *testing.T) {
			f := newSearchFixture(true, true)
			f.embedder.redacted = true
			f.index.fulltextFn = func(context.Context, string, domain.MessageSearchFilter, int) ([]domain.SearchHit, error) {
				return searchHits(1, 2, 3, 4, 5, 6), nil
			}
			f.repo.personalIDs = []int64{503}
			f.repo.loadItemsFn = searchDB(
				searchRow(1, 101, 501, "other@example.test"),
				searchRow(2, 101, 502, "Почта: Lead@example.test"),
				searchRow(3, 101, 503, "Личное: lead@example.test"),
				searchRow(4, 201, 504, "Чужое: lead@example.test"),
				searchRow(5, 101, 505, "backup.lead@example.test"),
				searchRow(6, 101, 506, "lead@example.test.invalid"),
			)
			q := domain.MessageSearchQuery{Mode: mode, Query: "lead@example.test"}
			res, err := f.usecase().Search(searchManagerCtx(t, 11), searchCompanyID, q)
			wantMode, wantIDs := domain.SearchModeHybrid, []int64{2}
			if mode == domain.SearchModeVector {
				wantMode, wantIDs = domain.SearchModeVector, nil
			}
			if err != nil || res.ModeUsed != wantMode || res.Degraded || res.Items == nil || !slices.Equal(searchItemIDs(res.Items), wantIDs) {
				t.Fatalf("result = %+v, err = %v", res, err)
			}
			if f.embedCalls() != 0 || f.index.vectorCalls != 0 {
				t.Fatal("redacted query must not reach embeddings or kNN")
			}
		})
	}
}

func TestSearchRedactionError(t *testing.T) {
	for _, mode := range []domain.SearchMode{domain.SearchModeVector, domain.SearchModeHybrid, domain.SearchModeAuto} {
		f := newSearchFixture(true, true)
		f.embedder.redactionErr = domain.ErrUnavailable
		res, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Mode: mode, Query: "текст"})
		if mode == domain.SearchModeAuto {
			if err != nil || !res.Degraded || res.ModeUsed != domain.SearchModeFulltext {
				t.Fatalf("auto result = %+v, err = %v", res, err)
			}
		} else if !errors.Is(err, domain.ErrUnavailable) {
			t.Fatalf("%s error = %v", mode, err)
		}
		if f.embedCalls() != 0 || f.index.vectorCalls != 0 {
			t.Fatal("query sent after redaction failure")
		}
	}
}

func TestSearchHybridRelevance(t *testing.T) {
	const mini = "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2"
	for _, tc := range []struct {
		name, model, query string
		mode               domain.SearchMode
		fulltext           []int64
		scores             []float64
		want               []int64
	}{
		{"auto rejects weak tail", "bge-m3", "возврат денег", domain.SearchModeAuto, nil, []float64{.812, .746}, []int64{1}},
		{"nothing relevant", "BAAI/bge-m3", "вечеринка", domain.SearchModeHybrid, nil, []float64{.691, .684}, nil},
		{"weak short query after ACL", "bge-m3", "субботняя вечеринка", domain.SearchModeHybrid, []int64{4}, []float64{.802, .785, .65, .98}, nil},
		{"weak one word", mini, "вечеринка", domain.SearchModeAuto, nil, []float64{.745, .701}, nil},
		{"confident short query", "bge-m3", "рекламация", domain.SearchModeHybrid, nil, []float64{.80, .75}, []int64{1}},
		{"long query", "bge-m3", "возврат за неисправность", domain.SearchModeHybrid, nil, []float64{.802, .785}, []int64{1, 2}},
		{"single candidate", mini, "рекламация", domain.SearchModeHybrid, nil, []float64{.71}, []int64{1}},
		{"exact short query", mini, "смена пароля", domain.SearchModeHybrid, nil, []float64{.745, .701}, []int64{2}},
		{"strong short query", "bge-m3", "возврат", domain.SearchModeHybrid, nil, []float64{.82, .81}, []int64{1, 2}},
		{"close neighbours after ACL", "bge-m3:latest", "рекламация", domain.SearchModeHybrid, nil, []float64{.88, .82, .819, .99}, []int64{1, 2}},
		{"shared leader after ACL", "bge-m3", "брак из-за доставки", domain.SearchModeHybrid, []int64{4, 1, 2}, []float64{.75, .749, .68, .99}, []int64{1}},
		{"short shared leader without tolerance", mini, "северное сияние", domain.SearchModeHybrid, []int64{3}, []float64{.50, .48, .694}, nil},
		{"only shared leader has tolerance", mini, "возврат денег покупателю", domain.SearchModeAuto, []int64{1, 2}, []float64{.69, .68}, []int64{1}},
		{"shared leader at floor minus tolerance", mini, "возврат денег покупателю", domain.SearchModeHybrid, []int64{1}, []float64{.67}, []int64{1}},
		{"below shared leader tolerance", "bge-m3", "возврат денег покупателю", domain.SearchModeHybrid, []int64{1}, []float64{.749}, nil},
		{"different leaders", "bge-m3", "возврат денег покупателю", domain.SearchModeHybrid, []int64{2, 1}, []float64{.77, .76}, nil},
		{"shared leader with wrong code", "bge-m3", "где заказ ТН-123", domain.SearchModeHybrid, []int64{1}, []float64{.77}, nil},
		{"MiniLM floor and gap", mini, "рекламация", domain.SearchModeHybrid, nil, []float64{.79, .73, .71}, []int64{1, 2}},
		{"MiniLM no match", "paraphrase-multilingual-MiniLM-L12-v2", "вечеринка", domain.SearchModeHybrid, nil, []float64{.699, .68}, nil},
		{"weak exact and missing vector", "bge-m3", "смена пароля", domain.SearchModeHybrid, []int64{3, 2}, []float64{.64}, []int64{2}},
		{"exact before snippet", "bge-m3", "смена пароля", domain.SearchModeHybrid, nil, []float64{.64, .60}, []int64{2}},
		{"code rejects near match", "bge-m3", "где ТН-123?", domain.SearchModeHybrid, []int64{1, 3}, []float64{.96, .95, .40}, []int64{3}},
		{"no matching code", "bge-m3", "ТН-124", domain.SearchModeAuto, []int64{1}, []float64{.96, .95}, nil},
		{"unknown model unchanged", "other", "вечеринка", domain.SearchModeHybrid, nil, []float64{.53, .50}, []int64{1, 2}},
		{"no vectors", "bge-m3", "рекламация", domain.SearchModeHybrid, []int64{2, 1}, nil, []int64{2, 1}},
		{"vector unchanged", "bge-m3", "вечеринка", domain.SearchModeVector, nil, []float64{.53, .50}, []int64{1, 2}},
		{"fulltext unchanged", "bge-m3", "рекламация", domain.SearchModeFulltext, []int64{2, 1}, nil, []int64{2, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSearchFixture(true, true)
			f.embedder.model = tc.model
			f.repo.personalIDs = []int64{504}
			f.repo.loadItemsFn = searchDB(
				searchRow(1, 101, 501, "Возврат за бракованный товар ТН-1234"),
				searchRow(2, 101, 502, strings.Repeat("я", domain.SearchSnippetRunes)+" смена пароля"),
				searchRow(3, 101, 503, "ТН-123 передана в доставку у северных ворот"),
				searchRow(4, 101, 504, "Личный чат"),
			)
			f.index.fulltextFn = func(context.Context, string, domain.MessageSearchFilter, int) ([]domain.SearchHit, error) {
				return searchHits(tc.fulltext...), nil
			}
			f.index.vectorFn = func(context.Context, []float32, domain.MessageSearchFilter, int) ([]domain.SearchHit, error) {
				hits := make([]domain.SearchHit, len(tc.scores))
				for i, score := range tc.scores {
					hits[i] = domain.SearchHit{MessageID: int64(i + 1), Score: score}
				}
				slices.SortFunc(hits, func(a, b domain.SearchHit) int { return cmp.Compare(b.Score, a.Score) })
				return hits, nil
			}
			res, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: tc.query, Mode: tc.mode})
			if err != nil || res.Items == nil || !slices.Equal(searchItemIDs(res.Items), tc.want) {
				t.Fatalf("got %+v, %v, want IDs %v", res, err, tc.want)
			}
		})
	}
}

func TestSearchHybridRRF(t *testing.T) {
	hybrid := func(t *testing.T, fulltext, vector []domain.SearchHit, limit int, rows ...domain.MessageSearchItem) (*searchFixture, domain.MessageSearchResult) {
		t.Helper()
		f := newSearchFixture(true, true)
		f.index.fulltextFn = func(context.Context, string, domain.MessageSearchFilter, int) ([]domain.SearchHit, error) {
			return fulltext, nil
		}
		f.index.vectorFn = func(context.Context, []float32, domain.MessageSearchFilter, int) ([]domain.SearchHit, error) {
			return vector, nil
		}
		if len(rows) > 0 {
			f.repo.loadItemsFn = searchDB(rows...)
		}
		res, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: "оплата", Mode: domain.SearchModeHybrid, Limit: limit})
		if err != nil {
			t.Fatalf("Search: %v", err)
		}
		return f, res
	}

	t.Run("order and scores", func(t *testing.T) {
		f, res := hybrid(t, searchHits(1, 2, 3), searchHits(3, 1, 4), 0)
		if got := searchItemIDs(res.Items); !slices.Equal(got, []int64{3, 1, 4, 2}) {
			t.Fatalf("items = %v, want [3 1 4 2]", got)
		}
		want := []float64{1.0/2 + 0.25/4, 1.0/3 + 0.25/2, 1.0 / 4, 0.25 / 3}
		for i, item := range res.Items {
			if !searchAlmostEqual(item.Score, want[i]) {
				t.Fatalf("score[%d] = %v, want %v", i, item.Score, want[i])
			}
		}
		if !slices.Equal(f.repo.loadItemsIDs[0], []int64{3, 1, 4, 2}) {
			t.Fatalf("hydrated ids = %v, want RRF order", f.repo.loadItemsIDs[0])
		}
	})

	t.Run("tie broken by message id desc", func(t *testing.T) {
		// Text rank 1 and vector rank 7 both contribute 0.125.
		_, res := hybrid(t, searchHits(5), searchHits(10, 11, 12, 13, 14, 15, 6), 0)
		if got := searchItemIDs(res.Items); !slices.Equal(got, []int64{6, 5}) {
			t.Fatalf("items = %v, want [6 5]", got)
		}
		if res.Items[0].Score != res.Items[1].Score {
			t.Fatalf("tied scores differ: %v", res.Items)
		}
	})

	t.Run("missing rows are dropped and order is kept", func(t *testing.T) {
		_, res := hybrid(t, searchHits(1, 2, 3), searchHits(3, 1, 4), 0,
			searchRow(1, 101, 501, "a"), searchRow(2, 101, 501, "b"), searchRow(4, 101, 501, "d"))
		if got := searchItemIDs(res.Items); !slices.Equal(got, []int64{1, 4, 2}) {
			t.Fatalf("items = %v, want [1 4 2]", got)
		}
	})

	t.Run("limit applies after hydration", func(t *testing.T) {
		f, res := hybrid(t, searchHits(1, 2, 3), searchHits(3, 1, 4), 2,
			searchRow(2, 101, 501, "b"), searchRow(3, 101, 501, "c"), searchRow(4, 101, 501, "d"))
		if got := searchItemIDs(res.Items); !slices.Equal(got, []int64{3, 4}) {
			t.Fatalf("items = %v, want [3 4]", got)
		}
		if !slices.Equal(f.index.ks, []int{6, 6}) {
			t.Fatalf("k = %v, want limit*3 for each list", f.index.ks)
		}
	})

	t.Run("candidate count is capped", func(t *testing.T) {
		f, _ := hybrid(t, nil, nil, domain.MaxSearchLimit)
		if !slices.Equal(f.index.ks, []int{100, 100}) {
			t.Fatalf("k = %v, want 100", f.index.ks)
		}
		if f.repo.loadItemsCalls != 0 {
			t.Fatal("no candidates must not query PostgreSQL")
		}
	})

	t.Run("duplicate and invalid hits are ignored", func(t *testing.T) {
		hits := []domain.SearchHit{{MessageID: 0}, {MessageID: 2}, {MessageID: 2}, {MessageID: -3}, {MessageID: 1}}
		_, res := hybrid(t, hits, nil, 0)
		if got := searchItemIDs(res.Items); !slices.Equal(got, []int64{2, 1}) {
			t.Fatalf("items = %v, want [2 1]", got)
		}
		if !searchAlmostEqual(res.Items[0].Score, 1.0/61) || !searchAlmostEqual(res.Items[1].Score, 1.0/62) {
			t.Fatalf("scores = %v, %v", res.Items[0].Score, res.Items[1].Score)
		}
	})
}

func TestSearchRBAC(t *testing.T) {
	t.Run("manager sees only own accounts and foreign employee id is ignored", func(t *testing.T) {
		f := newSearchFixture(true, true)
		res, err := f.usecase().Search(searchManagerCtx(t, 11), searchCompanyID, domain.MessageSearchQuery{Query: "договор", EmployeeID: searchI64(12)})
		if err != nil {
			t.Fatalf("Search: %v", err)
		}
		if !slices.Equal(f.accounts.calls, []int64{11}) {
			t.Fatalf("ListByEmployee calls = %v, want own employee 11", f.accounts.calls)
		}
		for _, filter := range f.index.filters {
			if filter.CompanyID != searchCompanyID || !slices.Equal(filter.AccountIDs, []int64{101, 102}) {
				t.Fatalf("index filter = %+v, want company 7 and accounts [101 102]", filter)
			}
		}
		if res.ModeUsed != domain.SearchModeHybrid || len(res.Items) == 0 {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("manager fallback is restricted to own employee", func(t *testing.T) {
		f := newSearchFixture(false, false)
		if _, err := f.usecase().Search(searchManagerCtx(t, 11), searchCompanyID, domain.MessageSearchQuery{Query: "договор", EmployeeID: searchI64(12)}); err != nil {
			t.Fatalf("Search: %v", err)
		}
		if got := f.repo.fallbackQuery[0].EmployeeID; got == nil || *got != 11 {
			t.Fatalf("fallback employee = %v, want 11", got)
		}
	})

	t.Run("manager without accounts gets empty result without backends", func(t *testing.T) {
		for _, tc := range []struct {
			indexOn, embedderOn bool
			mode                domain.SearchMode
			degraded            bool
		}{
			{true, true, domain.SearchModeHybrid, false},
			{true, false, domain.SearchModeFulltext, true},
			{false, false, domain.SearchModePostgres, true},
		} {
			f := newSearchFixture(tc.indexOn, tc.embedderOn)
			res, err := f.usecase().Search(searchManagerCtx(t, 13), searchCompanyID, domain.MessageSearchQuery{Query: "договор"})
			if err != nil {
				t.Fatalf("Search: %v", err)
			}
			if res.Items == nil || len(res.Items) != 0 || res.ModeUsed != tc.mode || res.Degraded != tc.degraded {
				t.Fatalf("result = %+v, want empty %s degraded=%v", res, tc.mode, tc.degraded)
			}
			fulltext, vector := f.indexCalls()
			if fulltext+vector+f.embedCalls()+f.repo.loadItemsCalls+f.repo.fallbackCalls != 0 {
				t.Fatal("manager without accounts must not reach the index, embeddings or PostgreSQL search")
			}
			body, err := json.Marshal(res)
			if err != nil || !strings.Contains(string(body), `"items":[]`) {
				t.Fatalf("json = %s, %v", body, err)
			}
		}
	})

	t.Run("manager narrows by own account", func(t *testing.T) {
		f := newSearchFixture(true, false)
		if _, err := f.usecase().Search(searchManagerCtx(t, 11), searchCompanyID, domain.MessageSearchQuery{Query: "договор", AccountID: searchI64(102)}); err != nil {
			t.Fatalf("Search: %v", err)
		}
		if !slices.Equal(f.index.filters[0].AccountIDs, []int64{102}) {
			t.Fatalf("accounts = %v, want [102]", f.index.filters[0].AccountIDs)
		}
	})

	t.Run("manager with foreign account gets empty result", func(t *testing.T) {
		f := newSearchFixture(true, true)
		res, err := f.usecase().Search(searchManagerCtx(t, 11), searchCompanyID, domain.MessageSearchQuery{Query: "договор", AccountID: searchI64(201)})
		if err != nil || res.Items == nil || len(res.Items) != 0 || f.index.fulltextCalls != 0 {
			t.Fatalf("result = %+v, err = %v, fulltext calls = %d", res, err, f.index.fulltextCalls)
		}
	})

	t.Run("owner with account outside employee gets empty result", func(t *testing.T) {
		f := newSearchFixture(true, true)
		res, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{
			Query: "договор", EmployeeID: searchI64(12), AccountID: searchI64(101),
		})
		if err != nil || res.Items == nil || len(res.Items) != 0 {
			t.Fatalf("result = %+v, err = %v", res, err)
		}
		fulltext, vector := f.indexCalls()
		if fulltext+vector+f.embedCalls()+f.repo.loadItemsCalls != 0 {
			t.Fatal("empty account intersection must not reach the backends")
		}
	})

	t.Run("owner filters by employee accounts", func(t *testing.T) {
		f := newSearchFixture(true, false)
		if _, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: "договор", EmployeeID: searchI64(12)}); err != nil {
			t.Fatalf("Search: %v", err)
		}
		if !slices.Equal(f.accounts.calls, []int64{12}) || !slices.Equal(f.index.filters[0].AccountIDs, []int64{201}) {
			t.Fatalf("calls = %v filter = %+v", f.accounts.calls, f.index.filters[0])
		}
	})

	t.Run("owner without filters searches whole company", func(t *testing.T) {
		f := newSearchFixture(true, false)
		day := searchDay(t, "2026-12-01")
		if _, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{
			Query: "договор", ChatID: searchI64(501), From: day, To: day,
		}); err != nil {
			t.Fatalf("Search: %v", err)
		}
		filter := f.index.filters[0]
		if len(f.accounts.calls) != 0 || filter.AccountIDs != nil || filter.CompanyID != searchCompanyID {
			t.Fatalf("filter = %+v, account calls = %v", filter, f.accounts.calls)
		}
		if filter.ChatID == nil || *filter.ChatID != 501 || filter.From == nil || !filter.From.Equal(*day) || filter.To == nil || !filter.To.Equal(*day) {
			t.Fatalf("filter = %+v, want chat 501 and dates", filter)
		}
	})

	t.Run("owner account filter without employee", func(t *testing.T) {
		f := newSearchFixture(true, false)
		if _, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: "договор", AccountID: searchI64(201)}); err != nil {
			t.Fatalf("Search: %v", err)
		}
		if len(f.accounts.calls) != 0 || !slices.Equal(f.index.filters[0].AccountIDs, []int64{201}) {
			t.Fatalf("filter = %+v", f.index.filters[0])
		}
	})

	t.Run("foreign rows from account listing are ignored", func(t *testing.T) {
		f := newSearchFixture(true, false)
		f.accounts.byEmployee[11] = append(f.accounts.byEmployee[11],
			domain.Account{ID: 301, CompanyID: searchCompanyID, EmployeeID: 99})
		if _, err := f.usecase().Search(searchManagerCtx(t, 11), searchCompanyID, domain.MessageSearchQuery{Query: "договор"}); err != nil {
			t.Fatalf("Search: %v", err)
		}
		if !slices.Equal(f.index.filters[0].AccountIDs, []int64{101, 102}) {
			t.Fatalf("accounts = %v, want [101 102]", f.index.filters[0].AccountIDs)
		}
	})

	t.Run("rows outside the filter are dropped", func(t *testing.T) {
		f := newSearchFixture(true, false)
		f.index.fulltextFn = func(context.Context, string, domain.MessageSearchFilter, int) ([]domain.SearchHit, error) {
			return searchHits(1, 2, 3, 4), nil
		}
		late := searchRow(4, 101, 501, "поздно")
		late.SentAt = time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
		f.repo.loadItemsFn = searchDB(
			searchRow(1, 101, 501, "ok"), searchRow(2, 201, 501, "foreign account"),
			searchRow(3, 101, 777, "other chat"), late,
		)
		day := searchDay(t, "2026-12-01")
		res, err := f.usecase().Search(searchManagerCtx(t, 11), searchCompanyID, domain.MessageSearchQuery{
			Query: "договор", ChatID: searchI64(501), From: day, To: day,
		})
		if err != nil {
			t.Fatalf("Search: %v", err)
		}
		if got := searchItemIDs(res.Items); !slices.Equal(got, []int64{1}) {
			t.Fatalf("items = %v, want only [1]", got)
		}
	})

	t.Run("access errors", func(t *testing.T) {
		foreignOwner := domain.WithAuthClaims(t.Context(), domain.AuthClaims{UserID: 3, CompanyID: 8, Role: domain.RoleOwner})
		managerWithoutEmployee := domain.WithAuthClaims(t.Context(), domain.AuthClaims{UserID: 4, CompanyID: searchCompanyID, Role: domain.RoleManager})
		for name, ctx := range map[string]context.Context{"foreign owner": foreignOwner, "manager without employee": managerWithoutEmployee} {
			f := newSearchFixture(true, true)
			if _, err := f.usecase().Search(ctx, searchCompanyID, domain.MessageSearchQuery{Query: "договор"}); !errors.Is(err, domain.ErrForbidden) {
				t.Fatalf("%s: expected ErrForbidden, got %v", name, err)
			}
			fulltext, vector := f.indexCalls()
			if fulltext+vector+len(f.accounts.calls) != 0 {
				t.Fatalf("%s: forbidden request reached backends", name)
			}
		}
	})

	t.Run("account listing error is returned", func(t *testing.T) {
		f := newSearchFixture(true, true)
		f.accounts.err = domain.ErrForbidden
		if _, err := f.usecase().Search(searchManagerCtx(t, 11), searchCompanyID, domain.MessageSearchQuery{Query: "договор"}); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("expected listing error, got %v", err)
		}
		if f.index.fulltextCalls != 0 {
			t.Fatal("index must not be called after listing error")
		}
	})

	t.Run("hydration error is returned", func(t *testing.T) {
		f := newSearchFixture(true, true)
		f.repo.loadItemsFn = func(context.Context, int64, []int64) ([]domain.MessageSearchItem, error) {
			return nil, domain.ErrForbidden
		}
		if _, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: "договор"}); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("expected hydration error, got %v", err)
		}
		if f.repo.fallbackCalls != 0 {
			t.Fatal("PostgreSQL errors must not trigger the fallback")
		}
	})
}

func TestSearchSnippetAndItems(t *testing.T) {
	long := strings.Repeat("ж", 150) + strings.Repeat("щ", 100)
	short := "договор"
	check := func(t *testing.T, items []domain.MessageSearchItem) {
		t.Helper()
		if len(items) != 2 {
			t.Fatalf("items = %d, want 2", len(items))
		}
		snippet := items[0].Snippet
		if !utf8.ValidString(snippet) || utf8.RuneCountInString(snippet) != domain.SearchSnippetRunes {
			t.Fatalf("snippet has %d runes, valid=%v", utf8.RuneCountInString(snippet), utf8.ValidString(snippet))
		}
		if snippet != strings.Repeat("ж", 150)+strings.Repeat("щ", 50) {
			t.Fatal("snippet must be the first 200 runes")
		}
		if items[1].Snippet != short {
			t.Fatalf("short snippet = %q", items[1].Snippet)
		}
		for _, item := range items {
			if item.SentAt.Location() != time.UTC || item.ContactName != "Клиент" || item.ChatID != 501 {
				t.Fatalf("item = %+v", item)
			}
		}
	}

	t.Run("index results", func(t *testing.T) {
		f := newSearchFixture(true, false)
		f.repo.loadItemsFn = searchDB(searchRow(1, 101, 501, long), searchRow(2, 101, 501, short))
		res, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: "договор"})
		if err != nil {
			t.Fatalf("Search: %v", err)
		}
		check(t, res.Items)
	})

	t.Run("PostgreSQL results", func(t *testing.T) {
		f := newSearchFixture(false, false)
		f.repo.fallbackFn = func(context.Context, int64, domain.MessageSearchQuery) ([]domain.MessageSearchItem, error) {
			return []domain.MessageSearchItem{searchRow(9, 101, 501, long), searchRow(8, 101, 501, short)}, nil
		}
		res, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: "договор"})
		if err != nil {
			t.Fatalf("Search: %v", err)
		}
		check(t, res.Items)
		if !searchAlmostEqual(res.Items[0].Score, 1.0/61) || !searchAlmostEqual(res.Items[1].Score, 1.0/62) {
			t.Fatalf("fallback scores = %v, %v", res.Items[0].Score, res.Items[1].Score)
		}
	})

	t.Run("no matches gives empty array", func(t *testing.T) {
		for _, indexOn := range []bool{true, false} {
			f := newSearchFixture(indexOn, false)
			if indexOn {
				f.index.fulltextFn = func(context.Context, string, domain.MessageSearchFilter, int) ([]domain.SearchHit, error) {
					return nil, nil
				}
			} else {
				f.repo.fallbackFn = func(context.Context, int64, domain.MessageSearchQuery) ([]domain.MessageSearchItem, error) {
					return nil, nil
				}
			}
			res, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: "договор"})
			if err != nil || res.Items == nil || len(res.Items) != 0 {
				t.Fatalf("index=%v result = %+v, err = %v", indexOn, res, err)
			}
		}
	})
}

func TestIndexedSearchExcludesPersonalChats(t *testing.T) {
	for _, mode := range []domain.SearchMode{domain.SearchModeFulltext, domain.SearchModeVector, domain.SearchModeHybrid, domain.SearchModeAuto} {
		t.Run(string(mode), func(t *testing.T) {
			f := newSearchFixture(true, true)
			f.repo.personalIDs = []int64{501}
			uc := f.usecase()
			q := domain.MessageSearchQuery{Mode: mode, Query: "заказ", ChatID: searchI64(501)}
			result, err := uc.Search(searchOwnerCtx(t), searchCompanyID, q)
			if err != nil || result.Items == nil || len(result.Items) != 0 || len(f.index.filters) != 0 || f.embedCalls() != 0 {
				t.Fatalf("explicit personal chat: result=%+v, err=%v, filters=%v, embeddings=%d", result, err, f.index.filters, f.embedCalls())
			}

			// Simulate an index and a storage snapshot that still return stale hits.
			q.ChatID = nil
			f.repo.loadItemsFn = searchDB(searchRow(1, 101, 501, "private"), searchRow(2, 101, 502, "visible"), searchRow(3, 101, 502, "visible"))
			result, err = uc.Search(searchOwnerCtx(t), searchCompanyID, q)
			if err != nil || len(result.Items) == 0 || len(f.index.filters) == 0 || len(f.logs.calls) != 1 || !slices.Equal(f.logs.calls[0].chatIDs, []int64{502}) {
				t.Fatalf("unexpected result=%+v, err=%v, logs=%v", result, err, f.logs.calls)
			}
			for _, filter := range f.index.filters {
				if filter.CompanyID != searchCompanyID || !slices.Equal(filter.ExcludedChatIDs, f.repo.personalIDs) {
					t.Fatalf("missing pre-ranking exclusion: %+v", filter)
				}
			}
		})
	}
	t.Run("classification unavailable", func(t *testing.T) {
		f := newSearchFixture(true, true)
		f.repo.personalErr = errors.New("classification unavailable")
		_, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: "заказ"})
		if !errors.Is(err, f.repo.personalErr) || len(f.index.filters) != 0 || f.embedCalls() != 0 || f.repo.fallbackCalls != 0 {
			t.Fatalf("search must fail closed: %v", err)
		}
	})
}

func TestSearchReindex(t *testing.T) {
	t.Run("owner queues company messages", func(t *testing.T) {
		f := newSearchFixture(true, false)
		f.repo.enqueueFn = func(_ context.Context, companyID int64) (int64, error) {
			if companyID != searchCompanyID {
				t.Errorf("company = %d", companyID)
			}
			return 42, nil
		}
		res, err := f.usecase().Reindex(searchOwnerCtx(t), searchCompanyID)
		if err != nil || res.Queued != 42 {
			t.Fatalf("Reindex = %+v, %v", res, err)
		}
	})

	t.Run("manager is forbidden", func(t *testing.T) {
		f := newSearchFixture(true, false)
		if _, err := f.usecase().Reindex(searchManagerCtx(t, 11), searchCompanyID); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("expected ErrForbidden, got %v", err)
		}
		if f.repo.enqueueCalls != 0 {
			t.Fatal("manager must not enqueue messages")
		}
	})

	t.Run("foreign owner is forbidden", func(t *testing.T) {
		f := newSearchFixture(true, false)
		ctx := domain.WithAuthClaims(t.Context(), domain.AuthClaims{UserID: 3, CompanyID: 8, Role: domain.RoleOwner})
		if _, err := f.usecase().Reindex(ctx, searchCompanyID); !errors.Is(err, domain.ErrForbidden) || f.repo.enqueueCalls != 0 {
			t.Fatalf("expected ErrForbidden without enqueue, got %v (calls %d)", err, f.repo.enqueueCalls)
		}
	})

	t.Run("without index is unavailable", func(t *testing.T) {
		f := newSearchFixture(false, false)
		if _, err := f.usecase().Reindex(searchOwnerCtx(t), searchCompanyID); !errors.Is(err, domain.ErrUnavailable) || f.repo.enqueueCalls != 0 {
			t.Fatalf("expected ErrUnavailable without enqueue, got %v", err)
		}
	})

	t.Run("invalid company", func(t *testing.T) {
		f := newSearchFixture(true, false)
		if _, err := f.usecase().Reindex(t.Context(), 0); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("expected ErrValidation, got %v", err)
		}
	})

	t.Run("repository error is returned", func(t *testing.T) {
		f := newSearchFixture(true, false)
		f.repo.enqueueFn = func(context.Context, int64) (int64, error) { return 0, domain.ErrConflict }
		if _, err := f.usecase().Reindex(searchOwnerCtx(t), searchCompanyID); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("expected repository error, got %v", err)
		}
	})
}

func TestSearchEnsureIndex(t *testing.T) {
	if err := newSearchFixture(false, false).usecase().EnsureIndex(t.Context()); err != nil {
		t.Fatalf("EnsureIndex without index: %v", err)
	}
	f := newSearchFixture(true, false)
	f.index.ensureFn = func(ctx context.Context) error {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("EnsureIndex context has no deadline")
		}
		return fmt.Errorf("%w: connection refused", domain.ErrUnavailable)
	}
	if err := f.usecase().EnsureIndex(t.Context()); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable, got %v", err)
	}
}

// searchOutboxFixture: events 1..4 for messages 10..13; message 12 is gone,
// message 13 has only whitespace.
func searchOutboxFixture(embedderOn bool) *searchFixture {
	f := newSearchFixture(true, embedderOn)
	f.repo.claimFn = func(context.Context, int, time.Duration) ([]domain.SearchOutboxEvent, error) {
		return []domain.SearchOutboxEvent{
			{ID: 1, CompanyID: searchCompanyID, MessageID: 10},
			{ID: 2, CompanyID: searchCompanyID, MessageID: 11},
			{ID: 3, CompanyID: searchCompanyID, MessageID: 12},
			{ID: 4, CompanyID: searchCompanyID, MessageID: 13},
		}, nil
	}
	sentAt := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	f.repo.loadDocsFn = func(_ context.Context, ids []int64) ([]domain.SearchDocument, error) {
		if !slices.Equal(ids, []int64{10, 11, 12, 13}) {
			return nil, fmt.Errorf("unexpected ids %v", ids)
		}
		return []domain.SearchDocument{
			{MessageID: 10, CompanyID: searchCompanyID, AccountID: 101, ChatID: 501, SentAt: sentAt, Text: "Договор подписан"},
			{MessageID: 11, CompanyID: searchCompanyID, AccountID: 101, ChatID: 501, SentAt: sentAt, Text: "Не проходит платёж по карте"},
			{MessageID: 13, CompanyID: searchCompanyID, AccountID: 101, ChatID: 501, SentAt: sentAt, Text: " \n\t "},
		}, nil
	}
	return f
}

func TestSearchPrivacyRecheckedBeforeFirstEmbedding(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fresh  int
		hidden []int64
	}{
		{"mixed fresh batch", 3, []int64{502}},
		{"all hidden on retry", 0, []int64{501, 502}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, queue := searchQueueFixture(tc.fresh, 3-tc.fresh)
			load := f.repo.loadDocsFn
			f.repo.loadDocsFn = func(ctx context.Context, ids []int64) ([]domain.SearchDocument, error) {
				docs, err := load(ctx, ids)
				docs[0].ChatID = 502
				docs[2].Text = ""
				return docs, err
			}
			// The personal tag is confirmed after loading, while the worker
			// acknowledges the empty document.
			f.repo.completeFn = func(ctx context.Context, ids []int64) error {
				if slices.Contains(ids, 3) {
					f.repo.personalIDs = tc.hidden
				}
				return queue.complete(ctx, ids)
			}
			n, err := f.usecase().ProcessOutboxBatch(t.Context())
			if err != nil || n != 3 || len(queue.events) != 0 || len(f.repo.failed) != 0 {
				t.Fatalf("n=%d err=%v remaining=%v failed=%v", n, err, queue.events, f.repo.failed)
			}
			if len(tc.hidden) == 2 {
				if f.embedCalls() != 0 || len(f.index.indexed) != 0 {
					t.Fatal("all documents were personal before the first request")
				}
				return
			}
			if f.embedCalls() != 1 || !slices.Equal(f.embedder.texts[0], []string{searchQueueText(1002)}) ||
				len(f.index.indexed) != 1 || len(f.index.indexed[0]) != 1 || f.index.indexed[0][0].MessageID != 1002 {
				t.Fatalf("unexpected requests: texts=%v bulk=%v", f.embedder.texts, f.index.indexed)
			}
		})
	}

	t.Run("classification unavailable before first request", func(t *testing.T) {
		f, queue := searchQueueFixture(2, 0)
		f.repo.personalErr = errors.New("classification unavailable")
		_, err := f.usecase().ProcessOutboxBatch(t.Context())
		if !errors.Is(err, f.repo.personalErr) || f.embedCalls() != 0 || len(f.index.indexed) != 0 ||
			len(queue.events) != 2 || len(f.repo.failed) != 1 {
			t.Fatalf("err=%v calls=%d bulk=%v remaining=%v", err, f.embedCalls(), f.index.indexed, queue.events)
		}
	})
}

func TestSearchPrivacyRecheckedBeforeRetriesAndBulk(t *testing.T) {
	t.Run("confirmation during first embedding", func(t *testing.T) {
		f, queue := searchQueueFixture(4, 0)
		load := f.repo.loadDocsFn
		f.repo.loadDocsFn = func(ctx context.Context, ids []int64) ([]domain.SearchDocument, error) {
			docs, err := load(ctx, ids)
			docs[0].ChatID, docs[0].Text = 502, "PRIVATE"
			docs[3].ChatID, docs[3].Text = 503, "PRIVATE-LATER"
			return docs, err
		}
		f.embedder.embedFn = func(_ context.Context, texts []string) ([][]float32, error) {
			switch f.embedCalls() {
			case 1:
				f.repo.personalIDs = []int64{502}
				return nil, domain.ErrBadGateway
			case 2:
				f.repo.personalIDs = []int64{502, 503}
			}
			vectors := make([][]float32, len(texts))
			for i, text := range texts {
				if strings.HasPrefix(text, "PRIVATE") {
					t.Fatal("retry includes a personal message")
				}
				vectors[i] = []float32{1}
			}
			return vectors, nil
		}
		n, err := f.usecase().ProcessOutboxBatch(t.Context())
		if err != nil || n != 4 || len(queue.events) != 0 || len(f.index.indexed) != 1 || len(f.index.indexed[0]) != 2 {
			t.Fatalf("n=%d err=%v events=%v bulk=%v", n, err, queue.events, f.index.indexed)
		}
		for _, doc := range f.index.indexed[0] {
			if doc.ChatID != 501 || doc.Embedding == nil {
				t.Fatalf("expected only working documents with vectors, got %+v", doc)
			}
		}
	})

	t.Run("all confirmed during final ensure", func(t *testing.T) {
		f, queue := searchQueueFixture(2, 0)
		f.index.ensureFn = func(context.Context) error {
			if f.index.ensureCalls == 2 {
				f.repo.personalIDs = []int64{501}
			}
			return nil
		}
		_, err := f.usecase().ProcessOutboxBatch(t.Context())
		if err != nil || len(f.index.indexed) != 0 || len(queue.events) != 0 {
			t.Fatalf("err=%v indexed=%v remaining=%v", err, f.index.indexed, queue.events)
		}
	})

	t.Run("classification failed", func(t *testing.T) {
		f, queue := searchQueueFixture(2, 0)
		f.embedder.embedFn = func(context.Context, []string) ([][]float32, error) {
			f.repo.personalErr = errors.New("classification unavailable")
			return nil, domain.ErrBadGateway
		}
		_, err := f.usecase().ProcessOutboxBatch(t.Context())
		if !errors.Is(err, f.repo.personalErr) || f.embedCalls() != 1 || len(f.index.indexed) != 0 ||
			len(queue.events) != 2 || len(f.repo.completed) != 0 || len(f.repo.failed) != 1 {
			t.Fatalf("err=%v calls=%d bulk=%v remaining=%v", err, f.embedCalls(), f.index.indexed, queue.events)
		}
	})
}

func TestSearchProcessOutboxBatch(t *testing.T) {
	t.Run("indexes documents with vectors and completes events", func(t *testing.T) {
		f := searchOutboxFixture(true)
		f.repo.claimFn = func(ctx context.Context, limit int, lease time.Duration) ([]domain.SearchOutboxEvent, error) {
			if limit != 100 || lease != 2*time.Minute {
				t.Errorf("claim limit=%d lease=%v, want 100 and 2m", limit, lease)
			}
			return []domain.SearchOutboxEvent{
				{ID: 1, CompanyID: searchCompanyID, MessageID: 10},
				{ID: 2, CompanyID: searchCompanyID, MessageID: 11},
				{ID: 3, CompanyID: searchCompanyID, MessageID: 12},
				{ID: 4, CompanyID: searchCompanyID, MessageID: 13},
			}, nil
		}
		f.embedder.embedFn = func(ctx context.Context, texts []string) ([][]float32, error) {
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 30*time.Second {
				t.Error("document embedding needs a deadline of at most 30s")
			}
			return [][]float32{{1, 0}, {0, 1}}, nil
		}
		f.index.indexFn = func(ctx context.Context, docs []domain.SearchDocument) error {
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 30*time.Second {
				t.Error("bulk indexing needs a deadline of at most 30s")
			}
			return nil
		}
		uc := f.usecase()
		n, err := uc.ProcessOutboxBatch(t.Context())
		if err != nil || n != 4 {
			t.Fatalf("ProcessOutboxBatch = %d, %v", n, err)
		}
		if !slices.Equal(f.embedder.texts[0], []string{"Договор подписан", "Не проходит платёж по карте"}) {
			t.Fatalf("embedded texts = %q", f.embedder.texts[0])
		}
		if len(f.index.indexed) != 1 || len(f.index.indexed[0]) != 2 {
			t.Fatalf("indexed = %+v", f.index.indexed)
		}
		docs := f.index.indexed[0]
		if docs[0].MessageID != 10 || !slices.Equal(docs[0].Embedding, []float32{1, 0}) ||
			docs[1].MessageID != 11 || !slices.Equal(docs[1].Embedding, []float32{0, 1}) {
			t.Fatalf("indexed docs = %+v", docs)
		}
		if len(f.repo.completed) != 2 || !slices.Equal(f.repo.completed[0], []int64{3, 4}) || !slices.Equal(f.repo.completed[1], []int64{1, 2}) {
			t.Fatalf("completed = %v, want [[3 4] [1 2]]", f.repo.completed)
		}
		if len(f.repo.failed) != 0 {
			t.Fatalf("failed = %+v", f.repo.failed)
		}
		if f.index.ensureCalls != 2 {
			t.Fatalf("ensure calls = %d, want one before the claim and one before the bulk request", f.index.ensureCalls)
		}
	})

	t.Run("without embeddings indexes text only", func(t *testing.T) {
		f := searchOutboxFixture(false)
		n, err := f.usecase().ProcessOutboxBatch(t.Context())
		if err != nil || n != 4 {
			t.Fatalf("ProcessOutboxBatch = %d, %v", n, err)
		}
		for _, doc := range f.index.indexed[0] {
			if doc.Embedding != nil {
				t.Fatalf("doc %d has a vector", doc.MessageID)
			}
		}
		if len(f.repo.completed) != 2 || !slices.Equal(f.repo.completed[1], []int64{1, 2}) {
			t.Fatalf("completed = %v", f.repo.completed)
		}
	})

	t.Run("embedding failure indexes without vectors and keeps events", func(t *testing.T) {
		f := searchOutboxFixture(true)
		f.embedder.embedFn = func(context.Context, []string) ([][]float32, error) {
			return nil, fmt.Errorf("%w: provider rejected key sk-secret-123", domain.ErrUnavailable)
		}
		n, err := f.usecase().ProcessOutboxBatch(t.Context())
		if !errors.Is(err, domain.ErrUnavailable) || n != 4 {
			t.Fatalf("ProcessOutboxBatch = %d, %v; want partial failure", n, err)
		}
		if len(f.index.indexed) != 1 || len(f.index.indexed[0]) != 2 {
			t.Fatalf("documents must still be indexed: %+v", f.index.indexed)
		}
		for _, doc := range f.index.indexed[0] {
			if doc.Embedding != nil {
				t.Fatalf("doc %d has a vector", doc.MessageID)
			}
		}
		if len(f.repo.failed) != 1 || !slices.Equal(f.repo.failed[0].ids, []int64{1, 2}) {
			t.Fatalf("failed = %+v, want events [1 2]", f.repo.failed)
		}
		if reason := f.repo.failed[0].reason; reason != "embed documents: backend unavailable" || strings.Contains(reason, "sk-secret") {
			t.Fatalf("reason = %q", reason)
		}
		if len(f.repo.completed) != 1 || !slices.Equal(f.repo.completed[0], []int64{3, 4}) {
			t.Fatalf("only skipped events may be completed: %v", f.repo.completed)
		}
	})

	t.Run("wrong vector count is a bad gateway", func(t *testing.T) {
		f := searchOutboxFixture(true)
		f.embedder.embedFn = func(context.Context, []string) ([][]float32, error) { return [][]float32{{1}, {2}, {3}}, nil }
		_, err := f.usecase().ProcessOutboxBatch(t.Context())
		if !errors.Is(err, domain.ErrBadGateway) {
			t.Fatalf("expected ErrBadGateway, got %v", err)
		}
		if f.embedCalls() != 3 {
			t.Fatalf("embed calls = %d, want the batch and two probes", f.embedCalls())
		}
		if len(f.repo.failed) != 1 || f.repo.failed[0].reason != "embed documents: invalid backend response" {
			t.Fatalf("failed = %+v", f.repo.failed)
		}
		if f.index.indexed[0][0].Embedding != nil {
			t.Fatal("documents must be indexed without vectors")
		}
	})

	t.Run("indexing failure keeps all events", func(t *testing.T) {
		f := searchOutboxFixture(true)
		f.index.indexFn = func(context.Context, []domain.SearchDocument) error {
			return fmt.Errorf("%w: bulk item rejected", domain.ErrBadGateway)
		}
		n, err := f.usecase().ProcessOutboxBatch(t.Context())
		if !errors.Is(err, domain.ErrBadGateway) || n != 4 {
			t.Fatalf("ProcessOutboxBatch = %d, %v", n, err)
		}
		if len(f.repo.failed) != 1 || !slices.Equal(f.repo.failed[0].ids, []int64{1, 2}) || f.repo.failed[0].reason != "index documents: invalid backend response" {
			t.Fatalf("failed = %+v", f.repo.failed)
		}
		if len(f.repo.completed) != 1 || !slices.Equal(f.repo.completed[0], []int64{3, 4}) {
			t.Fatalf("completed = %v", f.repo.completed)
		}
	})

	t.Run("index deleted during embedding is created again before the bulk request", func(t *testing.T) {
		f := searchOutboxFixture(true)
		exists := false
		var steps []string
		f.index.ensureFn = func(context.Context) error {
			steps = append(steps, "ensure")
			exists = true
			return nil
		}
		f.embedder.embedFn = func(context.Context, []string) ([][]float32, error) {
			steps = append(steps, "embed")
			exists = false
			return [][]float32{{1, 0}, {0, 1}}, nil
		}
		f.index.indexFn = func(context.Context, []domain.SearchDocument) error {
			steps = append(steps, "index")
			if !exists {
				t.Error("bulk request would create the index with a dynamic mapping")
			}
			return nil
		}
		if n, err := f.usecase().ProcessOutboxBatch(t.Context()); err != nil || n != 4 {
			t.Fatalf("ProcessOutboxBatch = %d, %v", n, err)
		}
		if want := []string{"ensure", "embed", "ensure", "index"}; !slices.Equal(steps, want) {
			t.Fatalf("steps = %v, want %v", steps, want)
		}
	})

	t.Run("failed check before the bulk request postpones the documents", func(t *testing.T) {
		f := searchOutboxFixture(true)
		f.index.ensureFn = func(context.Context) error {
			if f.index.ensureCalls == 2 {
				return fmt.Errorf("%w: node secret-host refused", domain.ErrUnavailable)
			}
			return nil
		}
		n, err := f.usecase().ProcessOutboxBatch(t.Context())
		if !errors.Is(err, domain.ErrUnavailable) || n != 4 {
			t.Fatalf("ProcessOutboxBatch = %d, %v", n, err)
		}
		if f.embedCalls() != 1 || len(f.index.indexed) != 0 {
			t.Fatalf("embed calls = %d, bulk requests = %d; want 1 and 0", f.embedCalls(), len(f.index.indexed))
		}
		if len(f.repo.failed) != 1 || !slices.Equal(f.repo.failed[0].ids, []int64{1, 2}) || f.repo.failed[0].reason != "ensure index: backend unavailable" {
			t.Fatalf("failed = %+v", f.repo.failed)
		}
		if len(f.repo.completed) != 1 || !slices.Equal(f.repo.completed[0], []int64{3, 4}) {
			t.Fatalf("completed = %v", f.repo.completed)
		}
	})

	t.Run("document load failure postpones the batch", func(t *testing.T) {
		f := searchOutboxFixture(true)
		f.repo.loadDocsFn = func(context.Context, []int64) ([]domain.SearchDocument, error) { return nil, errors.New("db down") }
		if _, err := f.usecase().ProcessOutboxBatch(t.Context()); err == nil {
			t.Fatal("expected error")
		}
		if len(f.repo.failed) != 1 || !slices.Equal(f.repo.failed[0].ids, []int64{1, 2, 3, 4}) || f.repo.failed[0].reason != "load documents: failed" {
			t.Fatalf("failed = %+v", f.repo.failed)
		}
		if len(f.index.indexed) != 0 || f.embedCalls() != 0 {
			t.Fatal("nothing may be indexed without documents")
		}
	})

	t.Run("empty queue", func(t *testing.T) {
		f := newSearchFixture(true, true)
		n, err := f.usecase().ProcessOutboxBatch(t.Context())
		if err != nil || n != 0 || f.repo.claimCalls != 1 || f.repo.loadDocsCalls != 0 {
			t.Fatalf("ProcessOutboxBatch = %d, %v; claim=%d load=%d", n, err, f.repo.claimCalls, f.repo.loadDocsCalls)
		}
	})

	t.Run("authenticated context is rejected", func(t *testing.T) {
		f := newSearchFixture(true, true)
		if _, err := f.usecase().ProcessOutboxBatch(searchOwnerCtx(t)); !errors.Is(err, domain.ErrForbidden) || f.repo.claimCalls != 0 {
			t.Fatalf("expected ErrForbidden without claim, got %v", err)
		}
	})

	t.Run("without index is unavailable", func(t *testing.T) {
		f := newSearchFixture(false, false)
		if _, err := f.usecase().ProcessOutboxBatch(t.Context()); !errors.Is(err, domain.ErrUnavailable) || f.repo.claimCalls != 0 {
			t.Fatalf("expected ErrUnavailable without claim, got %v", err)
		}
	})

	t.Run("index is ensured before every batch and events are not claimed without it", func(t *testing.T) {
		f := newSearchFixture(true, false)
		ensureErr := fmt.Errorf("%w: cluster starting", domain.ErrUnavailable)
		f.index.ensureFn = func(context.Context) error { return ensureErr }
		uc := f.usecase()
		if _, err := uc.ProcessOutboxBatch(t.Context()); !errors.Is(err, domain.ErrUnavailable) || f.repo.claimCalls != 0 {
			t.Fatalf("first pass: %v, claim=%d", err, f.repo.claimCalls)
		}
		ensureErr = nil
		for range 2 {
			if _, err := uc.ProcessOutboxBatch(t.Context()); err != nil {
				t.Fatalf("ProcessOutboxBatch: %v", err)
			}
		}
		if f.index.ensureCalls != 3 || f.repo.claimCalls != 2 {
			t.Fatalf("ensure calls = %d claim calls = %d, want 3 and 2", f.index.ensureCalls, f.repo.claimCalls)
		}
		ensureErr = fmt.Errorf("%w: index deleted, cluster down", domain.ErrUnavailable)
		if _, err := uc.ProcessOutboxBatch(t.Context()); !errors.Is(err, domain.ErrUnavailable) || f.repo.claimCalls != 2 {
			t.Fatalf("pass after the index was lost: %v, claim=%d", err, f.repo.claimCalls)
		}
	})

	t.Run("successful startup EnsureIndex does not replace the check", func(t *testing.T) {
		f := newSearchFixture(true, false)
		uc := f.usecase()
		if err := uc.EnsureIndex(t.Context()); err != nil {
			t.Fatalf("EnsureIndex: %v", err)
		}
		if _, err := uc.ProcessOutboxBatch(t.Context()); err != nil {
			t.Fatalf("ProcessOutboxBatch: %v", err)
		}
		if f.index.ensureCalls != 2 {
			t.Fatalf("ensure calls = %d, want 2", f.index.ensureCalls)
		}
	})
}

func TestSearchRunIndexer(t *testing.T) {
	waitDone := func(t *testing.T, done <-chan struct{}) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("RunIndexer did not stop")
		}
	}

	t.Run("without index returns immediately", func(t *testing.T) {
		f := newSearchFixture(false, false)
		done := make(chan struct{})
		go func() {
			defer close(done)
			f.usecase().RunIndexer(t.Context(), time.Millisecond)
		}()
		waitDone(t, done)
		if f.repo.claimCalls != 0 {
			t.Fatal("RunIndexer without index must not touch the outbox")
		}
	})

	for _, interval := range []time.Duration{time.Hour, 0} {
		t.Run(fmt.Sprintf("first pass runs immediately and stops on cancel (interval %v)", interval), func(t *testing.T) {
			f := newSearchFixture(true, false)
			claimed := make(chan struct{}, 10)
			f.repo.claimFn = func(context.Context, int, time.Duration) ([]domain.SearchOutboxEvent, error) {
				claimed <- struct{}{}
				return []domain.SearchOutboxEvent{}, nil
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan struct{})
			go func() {
				defer close(done)
				f.usecase().RunIndexer(ctx, interval)
			}()
			select {
			case <-claimed:
			case <-time.After(5 * time.Second):
				t.Fatal("first pass did not run")
			}
			cancel()
			waitDone(t, done)
			if f.repo.claimCalls != 1 {
				t.Fatalf("claim calls = %d, want 1", f.repo.claimCalls)
			}
		})
	}

	t.Run("full batches are drained without waiting for the ticker", func(t *testing.T) {
		f := newSearchFixture(true, false)
		second := make(chan struct{}, 1)
		calls := 0
		f.repo.claimFn = func(context.Context, int, time.Duration) ([]domain.SearchOutboxEvent, error) {
			calls++
			if calls == 1 {
				events := make([]domain.SearchOutboxEvent, 100)
				for i := range events {
					events[i] = domain.SearchOutboxEvent{ID: int64(i + 1), CompanyID: searchCompanyID, MessageID: int64(1000 + i)}
				}
				return events, nil
			}
			second <- struct{}{}
			return []domain.SearchOutboxEvent{}, nil
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			f.usecase().RunIndexer(ctx, time.Hour)
		}()
		select {
		case <-second:
		case <-time.After(5 * time.Second):
			t.Fatal("full batch was not followed by another pass")
		}
		cancel()
		waitDone(t, done)
		if f.repo.claimCalls != 2 || len(f.repo.completed) != 1 || len(f.repo.completed[0]) != 100 {
			t.Fatalf("claim calls = %d completed = %d batches", f.repo.claimCalls, len(f.repo.completed))
		}
	})

	t.Run("failed pass waits for the next tick", func(t *testing.T) {
		f := newSearchFixture(true, false)
		claimed := make(chan struct{}, 10)
		f.repo.claimFn = func(context.Context, int, time.Duration) ([]domain.SearchOutboxEvent, error) {
			claimed <- struct{}{}
			return nil, errors.New("db down")
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			f.usecase().RunIndexer(ctx, time.Hour)
		}()
		<-claimed
		cancel()
		waitDone(t, done)
		if f.repo.claimCalls != 1 {
			t.Fatalf("claim calls = %d, want 1", f.repo.claimCalls)
		}
	})
}

// searchChatsFixture: every mode returns messages 1..3 from chats 502, 501, 502.
func searchChatsFixture(indexOn, embedderOn bool) *searchFixture {
	f := newSearchFixture(indexOn, embedderOn)
	rows := []domain.MessageSearchItem{searchRow(1, 101, 502, "a"), searchRow(2, 101, 501, "b"), searchRow(3, 101, 502, "c")}
	f.repo.loadItemsFn = searchDB(rows...)
	f.repo.fallbackFn = func(context.Context, int64, domain.MessageSearchQuery) ([]domain.MessageSearchItem, error) {
		return rows, nil
	}
	if indexOn {
		f.index.fulltextFn = func(context.Context, string, domain.MessageSearchFilter, int) ([]domain.SearchHit, error) {
			return searchHits(1, 2, 3), nil
		}
		f.index.vectorFn = func(context.Context, []float32, domain.MessageSearchFilter, int) ([]domain.SearchHit, error) {
			return searchHits(3, 1, 2), nil
		}
	}
	return f
}

func TestSearchAccessLog(t *testing.T) {
	const query = "секретный запрос"
	backendDown := fmt.Errorf("%w: backend down", domain.ErrUnavailable)
	modes := []struct {
		name        string
		indexOn     bool
		embedderOn  bool
		mode        domain.SearchMode
		fulltextErr error
		embedErr    error
		wantMode    domain.SearchMode
	}{
		{name: "auto without index", mode: domain.SearchModeAuto, wantMode: domain.SearchModePostgres},
		{name: "auto after full-text failure", indexOn: true, embedderOn: true, mode: domain.SearchModeAuto, fulltextErr: backendDown, wantMode: domain.SearchModePostgres},
		{name: "auto without embeddings", indexOn: true, mode: domain.SearchModeAuto, wantMode: domain.SearchModeFulltext},
		{name: "auto after embedding failure", indexOn: true, embedderOn: true, mode: domain.SearchModeAuto, embedErr: backendDown, wantMode: domain.SearchModeFulltext},
		{name: "auto hybrid", indexOn: true, embedderOn: true, mode: domain.SearchModeAuto, wantMode: domain.SearchModeHybrid},
		{name: "fulltext", indexOn: true, mode: domain.SearchModeFulltext, wantMode: domain.SearchModeFulltext},
		{name: "vector", indexOn: true, embedderOn: true, mode: domain.SearchModeVector, wantMode: domain.SearchModeVector},
		{name: "hybrid", indexOn: true, embedderOn: true, mode: domain.SearchModeHybrid, wantMode: domain.SearchModeHybrid},
	}
	for _, tt := range modes {
		build := func() *searchFixture {
			f := searchChatsFixture(tt.indexOn, tt.embedderOn)
			if tt.fulltextErr != nil {
				f.index.fulltextFn = func(context.Context, string, domain.MessageSearchFilter, int) ([]domain.SearchHit, error) {
					return nil, tt.fulltextErr
				}
			}
			if tt.embedErr != nil {
				f.embedder.embedFn = func(context.Context, []string) ([][]float32, error) { return nil, tt.embedErr }
			}
			return f
		}
		t.Run(tt.name, func(t *testing.T) {
			for name, tc := range map[string]struct {
				ctx    context.Context
				userID int64
			}{
				"owner":   {searchOwnerCtx(t), 1},
				"manager": {searchManagerCtx(t, 11), 2},
			} {
				f := build()
				res, err := f.usecase().Search(tc.ctx, searchCompanyID, domain.MessageSearchQuery{Query: query, Mode: tt.mode})
				if err != nil || res.ModeUsed != tt.wantMode || len(res.Items) != 3 {
					t.Fatalf("%s: result = %+v, %v", name, res, err)
				}
				if len(f.logs.calls) != 1 {
					t.Fatalf("%s: log calls = %+v, want one", name, f.logs.calls)
				}
				call := f.logs.calls[0]
				if call.companyID != searchCompanyID || call.userID != tc.userID || !slices.Equal(call.chatIDs, []int64{501, 502}) {
					t.Fatalf("%s: logged %+v, want company 7, user %d, chats [501 502]", name, call, tc.userID)
				}
			}
		})
		t.Run(tt.name+" with failing log", func(t *testing.T) {
			f := build()
			f.logs.err = errors.New("insert failed")
			res, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: query, Mode: tt.mode})
			if err == nil || strings.Contains(err.Error(), query) {
				t.Fatalf("expected log error without the query text, got %v", err)
			}
			if len(res.Items) != 0 || res.ModeUsed != "" || len(f.logs.calls) != 1 {
				t.Fatalf("result = %+v must not be returned without an access log record", res)
			}
		})
	}

	t.Run("error classes", func(t *testing.T) {
		for _, tc := range []struct {
			sentinel error
			kept     bool
		}{
			{domain.ErrForbidden, true},
			{context.Canceled, true},
			{context.DeadlineExceeded, true},
			{domain.ErrUnavailable, false},
			{domain.ErrConflict, false},
			{domain.ErrNotFound, false},
		} {
			f := searchChatsFixture(false, false)
			f.logs.err = fmt.Errorf("write log: %w", tc.sentinel)
			_, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: query})
			if err == nil || errors.Is(err, tc.sentinel) != tc.kept {
				t.Fatalf("%v: got %v, want class kept = %v", tc.sentinel, err, tc.kept)
			}
		}
	})

	t.Run("only returned chats are logged", func(t *testing.T) {
		f := searchChatsFixture(true, false)
		if _, err := f.usecase().Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: query, Limit: 1}); err != nil {
			t.Fatalf("Search: %v", err)
		}
		if len(f.logs.calls) != 1 || !slices.Equal(f.logs.calls[0].chatIDs, []int64{502}) {
			t.Fatalf("logged = %+v, want only chat 502", f.logs.calls)
		}
	})

	t.Run("without claims nothing is logged", func(t *testing.T) {
		for _, indexOn := range []bool{true, false} {
			f := searchChatsFixture(indexOn, false)
			res, err := f.usecase().Search(t.Context(), searchCompanyID, domain.MessageSearchQuery{Query: query})
			if err != nil || len(res.Items) != 3 || len(f.logs.calls) != 0 {
				t.Fatalf("index=%v result = %+v, %v, log calls = %d", indexOn, res, err, len(f.logs.calls))
			}
		}
		f := searchChatsFixture(false, false)
		uc := usecase.NewSearchUsecase(f.repo, f.accounts, nil, nil)
		if res, err := uc.Search(t.Context(), searchCompanyID, domain.MessageSearchQuery{Query: query}); err != nil || len(res.Items) != 3 {
			t.Fatalf("search without claims must not need the access log: %+v, %v", res, err)
		}
	})

	t.Run("empty result is not logged", func(t *testing.T) {
		noMatches := searchChatsFixture(true, false)
		noMatches.index.fulltextFn = func(context.Context, string, domain.MessageSearchFilter, int) ([]domain.SearchHit, error) {
			return []domain.SearchHit{}, nil
		}
		stale := searchChatsFixture(true, false)
		stale.repo.loadItemsFn = searchDB()
		noRows := searchChatsFixture(false, false)
		noRows.repo.fallbackFn = func(context.Context, int64, domain.MessageSearchQuery) ([]domain.MessageSearchItem, error) {
			return []domain.MessageSearchItem{}, nil
		}
		for name, tc := range map[string]struct {
			f   *searchFixture
			ctx context.Context
		}{
			"no matches":               {noMatches, searchOwnerCtx(t)},
			"candidates are gone":      {stale, searchOwnerCtx(t)},
			"no PostgreSQL matches":    {noRows, searchOwnerCtx(t)},
			"manager without accounts": {searchChatsFixture(true, true), searchManagerCtx(t, 13)},
		} {
			res, err := tc.f.usecase().Search(tc.ctx, searchCompanyID, domain.MessageSearchQuery{Query: query})
			if err != nil || res.Items == nil || len(res.Items) != 0 || len(tc.f.logs.calls) != 0 {
				t.Fatalf("%s: result = %+v, %v, log calls = %d", name, res, err, len(tc.f.logs.calls))
			}
		}
	})

	t.Run("missing log rejects authenticated search before any read", func(t *testing.T) {
		for name, logs := range map[string]usecase.SearchAccessLogRepository{"nil": nil, "typed nil": (*searchAccessLogStub)(nil)} {
			f := searchChatsFixture(true, true)
			uc := usecase.NewSearchUsecase(f.repo, f.accounts, f.index, f.embedder)
			uc.SetAccessLogRepository(logs)
			_, err := uc.Search(searchManagerCtx(t, 11), searchCompanyID, domain.MessageSearchQuery{Query: query})
			if err == nil || errors.Is(err, domain.ErrUnavailable) || errors.Is(err, domain.ErrValidation) || errors.Is(err, domain.ErrForbidden) {
				t.Fatalf("%s: expected an internal error, got %v", name, err)
			}
			fulltext, vector := f.indexCalls()
			if fulltext+vector+f.embedCalls()+f.repo.loadItemsCalls+f.repo.fallbackCalls+len(f.accounts.calls) != 0 {
				t.Fatalf("%s: messages were read without an access log", name)
			}
		}

		uc := usecase.NewSearchUsecase(nil, nil, nil, nil)
		if _, err := uc.Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: query, Mode: domain.SearchModeHybrid}); !errors.Is(err, domain.ErrUnavailable) {
			t.Fatalf("disabled explicit mode must stay ErrUnavailable, got %v", err)
		}
		if _, err := uc.Search(searchOwnerCtx(t), searchCompanyID, domain.MessageSearchQuery{Query: " "}); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("validation must stay first, got %v", err)
		}
	})
}

// searchQueue simulates search_index_outbox on the (fake) clock: new events are
// claimed before retries, claimed events are leased, failed ones wait for backoff.
// Event IDs are 1..n, event i belongs to message 1000+i.
type searchQueue struct {
	events []*searchQueueEvent
}

type searchQueueEvent struct {
	domain.SearchOutboxEvent
	readyAt time.Time
}

// searchQueueFixture fills the outbox with fresh events followed by retries. The
// provider rejects the given messages; as with texts over the token limit, they
// are longer than the accepted ones.
func searchQueueFixture(fresh, retries int, rejected ...int64) (*searchFixture, *searchQueue) {
	q := &searchQueue{}
	for i := range fresh + retries {
		ev := &searchQueueEvent{SearchOutboxEvent: domain.SearchOutboxEvent{ID: int64(i + 1), CompanyID: searchCompanyID, MessageID: int64(1001 + i)}}
		if i >= fresh {
			ev.Attempts = 1
		}
		q.events = append(q.events, ev)
	}
	f := newSearchFixture(true, true)
	f.repo.claimFn = q.claim
	f.repo.completeFn = q.complete
	f.repo.failFn = q.fail
	f.repo.loadDocsFn = func(_ context.Context, ids []int64) ([]domain.SearchDocument, error) {
		docs := make([]domain.SearchDocument, len(ids))
		for i, id := range ids {
			docs[i] = domain.SearchDocument{MessageID: id, CompanyID: searchCompanyID, AccountID: 101, ChatID: 501, Text: searchQueueText(id)}
			if slices.Contains(rejected, id) {
				docs[i].Text += strings.Repeat(" long", 20)
			}
		}
		return docs, nil
	}
	f.embedder.embedFn = searchEmbedRejecting(rejected...)
	return f, q
}

func (q *searchQueue) claim(_ context.Context, limit int, lease time.Duration) ([]domain.SearchOutboxEvent, error) {
	now := time.Now()
	picked := make([]*searchQueueEvent, 0, limit)
	for _, retries := range []bool{false, true} {
		for _, ev := range q.events {
			if len(picked) < limit && (ev.Attempts > 0) == retries && !ev.readyAt.After(now) {
				picked = append(picked, ev)
			}
		}
	}
	out := make([]domain.SearchOutboxEvent, len(picked))
	for i, ev := range picked {
		ev.readyAt = now.Add(lease)
		out[i] = ev.SearchOutboxEvent
	}
	slices.SortFunc(out, func(a, b domain.SearchOutboxEvent) int { return int(a.ID - b.ID) })
	return out, nil
}

func (q *searchQueue) complete(_ context.Context, ids []int64) error {
	q.events = slices.DeleteFunc(q.events, func(ev *searchQueueEvent) bool { return slices.Contains(ids, ev.ID) })
	return nil
}

func (q *searchQueue) fail(_ context.Context, ids []int64, _ string) error {
	for _, ev := range q.events {
		if slices.Contains(ids, ev.ID) {
			ev.readyAt = time.Now().Add(5 * time.Second << min(ev.Attempts, 9))
			ev.Attempts++
		}
	}
	return nil
}

func searchQueueText(messageID int64) string { return fmt.Sprintf("message %d", messageID) }

// searchEmbedRejecting embeds "message N" as {N} and rejects the whole request
// when it contains one of the given messages, as a provider returning 400 does.
func searchEmbedRejecting(rejected ...int64) func(context.Context, []string) ([][]float32, error) {
	return func(_ context.Context, texts []string) ([][]float32, error) {
		out := make([][]float32, len(texts))
		for i, text := range texts {
			var id int64
			if _, err := fmt.Sscanf(text, "message %d", &id); err != nil {
				return nil, err
			}
			if slices.Contains(rejected, id) {
				return nil, fmt.Errorf("%w: unexpected status 400", domain.ErrBadGateway)
			}
			out[i] = []float32{float32(id)}
		}
		return out, nil
	}
}

// checkSearchBatch verifies a single bulk request with all documents, where only
// the events in withoutVector have no vector and stay in the queue.
func checkSearchBatch(t *testing.T, f *searchFixture, size int, withoutVector []int64) {
	t.Helper()
	if len(f.index.indexed) != 1 || len(f.index.indexed[0]) != size {
		t.Fatalf("want one bulk request with %d documents, got %d requests", size, len(f.index.indexed))
	}
	done := make([]int64, 0, size)
	for _, doc := range f.index.indexed[0] {
		eventID := doc.MessageID - 1000
		if slices.Contains(withoutVector, eventID) {
			if doc.Embedding != nil {
				t.Fatalf("message %d has an unexpected vector", doc.MessageID)
			}
			continue
		}
		if !slices.Equal(doc.Embedding, []float32{float32(doc.MessageID)}) {
			t.Fatalf("message %d has vector %v", doc.MessageID, doc.Embedding)
		}
		done = append(done, eventID)
	}
	if got := slices.Sorted(slices.Values(slices.Concat(f.repo.completed...))); !slices.Equal(got, done) {
		t.Fatalf("completed = %v, want %v", got, done)
	}
	var failed []int64
	for _, call := range f.repo.failed {
		failed = append(failed, call.ids...)
	}
	slices.Sort(failed)
	if !slices.Equal(failed, withoutVector) {
		t.Fatalf("failed = %v, want %v", failed, withoutVector)
	}
}

func searchIDRange(from, to int64) []int64 {
	ids := make([]int64, 0, to-from+1)
	for id := from; id <= to; id++ {
		ids = append(ids, id)
	}
	return ids
}

func TestSearchRejectedTextsDoNotBlockTheBatch(t *testing.T) {
	for _, bad := range []int64{1, 38, 100} {
		t.Run(fmt.Sprintf("one rejected text at %d of 100", bad), func(t *testing.T) {
			f, _ := searchQueueFixture(100, 0, 1000+bad)
			n, err := f.usecase().ProcessOutboxBatch(t.Context())
			if n != 100 || !errors.Is(err, domain.ErrBadGateway) || !strings.Contains(err.Error(), "partial success: 1 of 100") {
				t.Fatalf("ProcessOutboxBatch = %d, %v; want explicit partial success", n, err)
			}
			checkSearchBatch(t, f, 100, []int64{bad})
			if f.embedCalls() > 16 {
				t.Fatalf("embed calls = %d, want at most 16 for one rejected text", f.embedCalls())
			}
			if reason := f.repo.failed[0].reason; reason != "embed documents: invalid backend response" {
				t.Fatalf("reason = %q", reason)
			}
		})
	}

	t.Run("rejected batch with accepted halves is a full success", func(t *testing.T) {
		f, _ := searchQueueFixture(100, 0)
		embed := searchEmbedRejecting()
		f.embedder.embedFn = func(ctx context.Context, texts []string) ([][]float32, error) {
			vectors, err := embed(ctx, texts)
			if len(texts) > 50 {
				return vectors[1:], err // the provider lost a vector
			}
			return vectors, err
		}
		if n, err := f.usecase().ProcessOutboxBatch(t.Context()); n != 100 || err != nil {
			t.Fatalf("ProcessOutboxBatch = %d, %v", n, err)
		}
		checkSearchBatch(t, f, 100, nil)
		if f.embedCalls() != 4 {
			t.Fatalf("embed calls = %d, want the batch, the probe and two halves", f.embedCalls())
		}
	})

	t.Run("empty vector is treated as a rejected text", func(t *testing.T) {
		f, _ := searchQueueFixture(8, 0)
		embed := searchEmbedRejecting()
		f.embedder.embedFn = func(ctx context.Context, texts []string) ([][]float32, error) {
			vectors, err := embed(ctx, texts)
			if i := slices.Index(texts, searchQueueText(1003)); i >= 0 {
				vectors[i] = nil
			}
			return vectors, err
		}
		if _, err := f.usecase().ProcessOutboxBatch(t.Context()); !errors.Is(err, domain.ErrBadGateway) {
			t.Fatalf("expected ErrBadGateway, got %v", err)
		}
		checkSearchBatch(t, f, 8, []int64{3})
	})

	t.Run("all texts rejected stop after two probes", func(t *testing.T) {
		f, _ := searchQueueFixture(100, 0, searchIDRange(1001, 1100)...)
		if _, err := f.usecase().ProcessOutboxBatch(t.Context()); !errors.Is(err, domain.ErrBadGateway) {
			t.Fatalf("expected ErrBadGateway, got %v", err)
		}
		checkSearchBatch(t, f, 100, searchIDRange(1, 100))
		if f.embedCalls() != 3 || len(f.embedder.texts[1]) != 1 || len(f.embedder.texts[2]) != 1 || f.embedder.texts[1][0] == f.embedder.texts[2][0] {
			t.Fatalf("embed calls = %d, want the batch and two probes with different texts", f.embedCalls())
		}
	})

	// shortTexts replaces the texts of some messages with short ones the provider rejects.
	shortTexts := func(f *searchFixture, short map[int64]string) {
		load, embed := f.repo.loadDocsFn, f.embedder.embedFn
		f.repo.loadDocsFn = func(ctx context.Context, ids []int64) ([]domain.SearchDocument, error) {
			docs, err := load(ctx, ids)
			for i := range docs {
				if text, ok := short[docs[i].MessageID]; ok {
					docs[i].Text = text
				}
			}
			return docs, err
		}
		f.embedder.embedFn = func(ctx context.Context, texts []string) ([][]float32, error) {
			if len(texts) == 0 {
				t.Error("empty embedding request")
			}
			for _, text := range short {
				if slices.Contains(texts, text) {
					return nil, fmt.Errorf("%w: unexpected status 400", domain.ErrBadGateway)
				}
			}
			return embed(ctx, texts)
		}
	}
	for _, tc := range []struct {
		name          string
		size          int
		short         map[int64]string
		withoutVector []int64
		requests      int
	}{
		{name: "only the shortest of 100", size: 100, short: map[int64]string{1060: "."}, withoutVector: []int64{60}, requests: 5},
		{name: "two equal shortest texts", size: 100, short: map[int64]string{1010: ".", 1060: "."}, withoutVector: []int64{10, 60}, requests: 5},
		{name: "equal up to surrounding spaces", size: 100, short: map[int64]string{1010: ".", 1060: " . "}, withoutVector: []int64{10, 60}, requests: 5},
		{name: "the shorter of two", size: 2, short: map[int64]string{1001: "."}, withoutVector: []int64{1}, requests: 3},
		{name: "no other text to probe", size: 3, short: map[int64]string{1001: ".", 1002: ".", 1003: "."}, withoutVector: []int64{1, 2, 3}, requests: 2},
	} {
		t.Run("rejected shortest text: "+tc.name, func(t *testing.T) {
			f, _ := searchQueueFixture(tc.size, 0)
			shortTexts(f, tc.short)
			if _, err := f.usecase().ProcessOutboxBatch(t.Context()); !errors.Is(err, domain.ErrBadGateway) {
				t.Fatalf("expected ErrBadGateway, got %v", err)
			}
			checkSearchBatch(t, f, tc.size, tc.withoutVector)
			if f.embedCalls() != tc.requests {
				t.Fatalf("embed calls = %d, want %d", f.embedCalls(), tc.requests)
			}
			for i, texts := range f.embedder.texts[2:] {
				if slices.ContainsFunc(texts, func(text string) bool { return strings.TrimSpace(text) == "." }) {
					t.Fatalf("rejected text was sent again in request %d", i+3)
				}
			}
		})
	}

	t.Run("provider failure in the second probe stops the split", func(t *testing.T) {
		f, _ := searchQueueFixture(100, 0)
		shortTexts(f, map[int64]string{1060: "."})
		embed := f.embedder.embedFn
		f.embedder.embedFn = func(ctx context.Context, texts []string) ([][]float32, error) {
			if f.embedCalls() == 3 {
				return nil, fmt.Errorf("%w: status 503", domain.ErrUnavailable)
			}
			return embed(ctx, texts)
		}
		if _, err := f.usecase().ProcessOutboxBatch(t.Context()); !errors.Is(err, domain.ErrUnavailable) {
			t.Fatalf("expected ErrUnavailable, got %v", err)
		}
		checkSearchBatch(t, f, 100, searchIDRange(1, 100))
		if f.embedCalls() != 3 {
			t.Fatalf("embed calls = %d, want 3", f.embedCalls())
		}
	})

	t.Run("single rejected text needs no probe", func(t *testing.T) {
		f, _ := searchQueueFixture(1, 0, 1001)
		if _, err := f.usecase().ProcessOutboxBatch(t.Context()); !errors.Is(err, domain.ErrBadGateway) {
			t.Fatalf("expected ErrBadGateway, got %v", err)
		}
		checkSearchBatch(t, f, 1, []int64{1})
		if f.embedCalls() != 1 {
			t.Fatalf("embed calls = %d, want 1", f.embedCalls())
		}
	})

	t.Run("probe is the first shortest text in runes and is not sent again", func(t *testing.T) {
		f, _ := searchQueueFixture(4, 0)
		texts := []string{"abcd", "ффф", "abc", "длинный текст"} // "ффф" is the longest of the first three in bytes
		f.repo.loadDocsFn = func(_ context.Context, ids []int64) ([]domain.SearchDocument, error) {
			docs := make([]domain.SearchDocument, len(ids))
			for i, id := range ids {
				docs[i] = domain.SearchDocument{MessageID: id, CompanyID: searchCompanyID, Text: texts[i]}
			}
			return docs, nil
		}
		f.embedder.embedFn = func(_ context.Context, batch []string) ([][]float32, error) {
			if slices.Contains(batch, texts[3]) {
				return nil, fmt.Errorf("%w: unexpected status 400", domain.ErrBadGateway)
			}
			out := make([][]float32, len(batch))
			for i, text := range batch {
				out[i] = []float32{float32(1001 + slices.Index(texts, text))}
			}
			return out, nil
		}
		if _, err := f.usecase().ProcessOutboxBatch(t.Context()); !errors.Is(err, domain.ErrBadGateway) {
			t.Fatalf("expected ErrBadGateway, got %v", err)
		}
		checkSearchBatch(t, f, 4, []int64{4})
		want := [][]string{texts, {texts[1]}, {texts[0]}, {texts[2], texts[3]}, {texts[2]}, {texts[3]}}
		if !slices.EqualFunc(f.embedder.texts, want, slices.Equal[[]string]) {
			t.Fatalf("requests = %q, want %q", f.embedder.texts, want)
		}
	})

	t.Run("request limit keeps received vectors", func(t *testing.T) {
		f, _ := searchQueueFixture(100, 0, searchIDRange(1001, 1074)...)
		if _, err := f.usecase().ProcessOutboxBatch(t.Context()); !errors.Is(err, domain.ErrBadGateway) {
			t.Fatalf("expected ErrBadGateway, got %v", err)
		}
		checkSearchBatch(t, f, 100, searchIDRange(1, 74))
		if f.embedCalls() != 32 {
			t.Fatalf("embed calls = %d, want the limit of 32", f.embedCalls())
		}
	})

	for _, tc := range []struct {
		failAt        int
		withoutVector []int64
	}{
		{failAt: 2, withoutVector: searchIDRange(1, 100)}, // the probe itself
		{failAt: 4, withoutVector: searchIDRange(51, 100)},
	} {
		t.Run(fmt.Sprintf("provider failure in request %d stops the split", tc.failAt), func(t *testing.T) {
			f, _ := searchQueueFixture(100, 0, 1100)
			embed := f.embedder.embedFn
			f.embedder.embedFn = func(ctx context.Context, texts []string) ([][]float32, error) {
				if f.embedCalls() >= tc.failAt {
					return nil, fmt.Errorf("%w: status 503", domain.ErrUnavailable)
				}
				return embed(ctx, texts)
			}
			if _, err := f.usecase().ProcessOutboxBatch(t.Context()); !errors.Is(err, domain.ErrUnavailable) {
				t.Fatalf("expected ErrUnavailable, got %v", err)
			}
			checkSearchBatch(t, f, 100, tc.withoutVector)
			if f.embedCalls() != tc.failAt {
				t.Fatalf("embed calls = %d, want %d", f.embedCalls(), tc.failAt)
			}
		})
	}

	for name, providerErr := range map[string]error{
		"unavailable":                        fmt.Errorf("%w: status 503", domain.ErrUnavailable),
		"timeout":                            context.DeadlineExceeded,
		"unavailable with bad gateway cause": fmt.Errorf("%w: %w", domain.ErrUnavailable, domain.ErrBadGateway),
	} {
		t.Run(name+" is not split", func(t *testing.T) {
			f, _ := searchQueueFixture(100, 0)
			f.embedder.embedFn = func(context.Context, []string) ([][]float32, error) { return nil, providerErr }
			if _, err := f.usecase().ProcessOutboxBatch(t.Context()); !errors.Is(err, domain.ErrUnavailable) {
				t.Fatalf("expected ErrUnavailable, got %v", err)
			}
			checkSearchBatch(t, f, 100, searchIDRange(1, 100))
			if f.embedCalls() != 1 {
				t.Fatalf("embed calls = %d, want 1", f.embedCalls())
			}
		})
	}

	t.Run("parts share one timeout and keep received vectors", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f, _ := searchQueueFixture(100, 0, 1100)
			embed := f.embedder.embedFn
			f.embedder.embedFn = func(ctx context.Context, texts []string) ([][]float32, error) {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(9 * time.Second):
					return embed(ctx, texts)
				}
			}
			start := time.Now()
			_, err := f.usecase().ProcessOutboxBatch(t.Context())
			if !errors.Is(err, domain.ErrUnavailable) || !strings.Contains(err.Error(), "partial success: 50 of 100") {
				t.Fatalf("expected partial success with ErrUnavailable, got %v", err)
			}
			if elapsed := time.Since(start); elapsed != 30*time.Second || f.embedCalls() != 4 {
				t.Fatalf("elapsed %v in %d requests, want 30s in 4 requests", elapsed, f.embedCalls())
			}
			checkSearchBatch(t, f, 100, searchIDRange(51, 100))
			if reason := f.repo.failed[0].reason; reason != "embed documents: backend unavailable" {
				t.Fatalf("reason = %q", reason)
			}
		})
	})
}

func TestSearchIndexerDrain(t *testing.T) {
	const interval = time.Hour
	unavailable := func(context.Context, []string) ([][]float32, error) {
		return nil, fmt.Errorf("%w: status 503", domain.ErrUnavailable)
	}
	// run starts the worker on a fake clock, lets the first pass finish and calls
	// check; nextTick lets one more pass finish. Every batch starts with
	// EnsureIndex, so the lock orders the checks before the following pass.
	run := func(t *testing.T, f *searchFixture, check func(t *testing.T, nextTick func())) {
		synctest.Test(t, func(t *testing.T) {
			var mu sync.Mutex
			ensure := f.index.ensureFn
			f.index.ensureFn = func(ctx context.Context) error {
				mu.Lock()
				defer mu.Unlock()
				if ensure != nil {
					return ensure(ctx)
				}
				return nil
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			uc := f.usecase()
			go uc.RunIndexer(ctx, interval)
			time.Sleep(10 * time.Minute)
			synctest.Wait()
			mu.Lock()
			defer mu.Unlock()
			check(t, func() {
				mu.Unlock()
				time.Sleep(interval)
				synctest.Wait()
				mu.Lock()
			})
		})
	}

	t.Run("hanging provider does not delay new messages", func(t *testing.T) {
		f, q := searchQueueFixture(250, 0)
		f.embedder.embedFn = func(ctx context.Context, _ []string) ([][]float32, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		var indexedAt []time.Time
		f.index.indexFn = func(context.Context, []domain.SearchDocument) error {
			indexedAt = append(indexedAt, time.Now())
			return nil
		}
		run(t, f, func(t *testing.T, nextTick func()) {
			if len(f.index.indexed) != 3 || len(slices.Concat(f.index.indexed...)) != 250 || f.repo.claimCalls != 3 {
				t.Fatalf("indexed %d documents in %d batches, claims = %d; want 250 in one pass",
					len(slices.Concat(f.index.indexed...)), len(f.index.indexed), f.repo.claimCalls)
			}
			if f.embedCalls() != 1 {
				t.Fatalf("embed calls = %d, want 1 per pass", f.embedCalls())
			}
			if !indexedAt[2].Equal(indexedAt[0]) {
				t.Fatalf("later batches waited %v for the provider", indexedAt[2].Sub(indexedAt[0]))
			}
			if len(q.events) != 250 || slices.ContainsFunc(q.events, func(ev *searchQueueEvent) bool { return ev.Attempts != 1 }) {
				t.Fatalf("every event must be postponed exactly once, %d left", len(q.events))
			}
			for _, call := range f.repo.failed {
				if call.reason != "embed documents: backend unavailable" {
					t.Fatalf("reason = %q", call.reason)
				}
			}

			// The next tick tries the provider again.
			f.embedder.embedFn = searchEmbedRejecting()
			nextTick()
			if f.embedCalls() != 4 || len(q.events) != 0 {
				t.Fatalf("after recovery: embed calls = %d, events left = %d; want 4 and 0", f.embedCalls(), len(q.events))
			}
		})
	})

	t.Run("failed retries wait for the tick", func(t *testing.T) {
		f, _ := searchQueueFixture(0, 250)
		f.embedder.embedFn = unavailable
		run(t, f, func(t *testing.T, nextTick func()) {
			if f.repo.claimCalls != 1 || f.embedCalls() != 1 {
				t.Fatalf("claims = %d embed calls = %d, want 1 and 1 before the tick", f.repo.claimCalls, f.embedCalls())
			}
			nextTick()
			if f.repo.claimCalls != 2 || f.embedCalls() != 2 {
				t.Fatalf("claims = %d embed calls = %d, want 2 and 2 after the tick", f.repo.claimCalls, f.embedCalls())
			}
		})
	})

	t.Run("failed batch with any retry waits for the tick", func(t *testing.T) {
		f, _ := searchQueueFixture(199, 101)
		f.embedder.embedFn = unavailable
		run(t, f, func(t *testing.T, _ func()) {
			if f.repo.claimCalls != 2 || f.embedCalls() != 1 {
				t.Fatalf("claims = %d embed calls = %d, want 2 and 1", f.repo.claimCalls, f.embedCalls())
			}
		})
	})

	t.Run("successful retries are drained in one pass", func(t *testing.T) {
		f, q := searchQueueFixture(0, 250)
		run(t, f, func(t *testing.T, _ func()) {
			if f.repo.claimCalls != 3 || len(q.events) != 0 {
				t.Fatalf("claims = %d, events left = %d; want 3 and 0", f.repo.claimCalls, len(q.events))
			}
		})
	})

	t.Run("one rejected text does not turn embeddings off", func(t *testing.T) {
		f, q := searchQueueFixture(250, 0, 1001)
		run(t, f, func(t *testing.T, _ func()) {
			if f.repo.claimCalls != 3 || len(q.events) != 1 || q.events[0].ID != 1 {
				t.Fatalf("claims = %d, events left = %d; want 3 and only event 1", f.repo.claimCalls, len(q.events))
			}
		})
	})

	t.Run("rejected probes turn embeddings off until the tick", func(t *testing.T) {
		f, q := searchQueueFixture(250, 0, searchIDRange(1001, 1250)...)
		run(t, f, func(t *testing.T, nextTick func()) {
			if len(slices.Concat(f.index.indexed...)) != 250 || f.repo.claimCalls != 3 || f.embedCalls() != 3 {
				t.Fatalf("indexed %d documents, claims = %d, embed calls = %d; want 250, 3 and 3",
					len(slices.Concat(f.index.indexed...)), f.repo.claimCalls, f.embedCalls())
			}
			nextTick()
			if f.embedCalls() != 6 || len(q.events) != 250 {
				t.Fatalf("after the tick: embed calls = %d, events left = %d; want 6 and 250", f.embedCalls(), len(q.events))
			}
		})
	})

	t.Run("rejected texts in every quarter converge to only those texts", func(t *testing.T) {
		bad := []int64{13, 38, 63, 88}
		f, q := searchQueueFixture(100, 0, 1013, 1038, 1063, 1088)
		run(t, f, func(t *testing.T, nextTick func()) {
			left := func() []int64 {
				ids := make([]int64, len(q.events))
				for i, ev := range q.events {
					ids[i] = ev.ID
				}
				return ids
			}
			if got := left(); len(got) >= 50 || f.embedCalls() > 32 {
				t.Fatalf("first pass left %d of 100 events in %d requests", len(got), f.embedCalls())
			}
			for pass := 2; len(q.events) > len(bad); pass++ {
				if pass > 4 {
					t.Fatalf("events left after %d passes: %v", pass-1, left())
				}
				before := f.embedCalls()
				nextTick()
				if calls := f.embedCalls() - before; calls > 32 {
					t.Fatalf("pass %d made %d requests", pass, calls)
				}
			}
			if got := left(); !slices.Equal(got, bad) {
				t.Fatalf("events left = %v, want %v", got, bad)
			}
			// The rejected texts alone cost three requests per pass.
			before := f.embedCalls()
			nextTick()
			if got := left(); !slices.Equal(got, bad) || f.embedCalls()-before != 3 {
				t.Fatalf("events left = %v after %d requests, want %v after 3", got, f.embedCalls()-before, bad)
			}
		})
	})

	t.Run("batch without documents does not turn embeddings off", func(t *testing.T) {
		f, q := searchQueueFixture(150, 0)
		load := f.repo.loadDocsFn
		f.repo.loadDocsFn = func(ctx context.Context, ids []int64) ([]domain.SearchDocument, error) {
			if slices.Contains(ids, 1001) {
				return []domain.SearchDocument{}, nil
			}
			return load(ctx, ids)
		}
		run(t, f, func(t *testing.T, _ func()) {
			if f.embedCalls() != 1 || len(q.events) != 0 || len(slices.Concat(f.index.indexed...)) != 50 {
				t.Fatalf("embed calls = %d, events left = %d", f.embedCalls(), len(q.events))
			}
		})
	})

	dbDown := errors.New("db down")
	for name, breakPass := range map[string]func(f *searchFixture){
		"index documents": func(f *searchFixture) {
			f.index.indexFn = func(context.Context, []domain.SearchDocument) error {
				return fmt.Errorf("%w: bulk rejected", domain.ErrBadGateway)
			}
		},
		"load documents": func(f *searchFixture) {
			f.repo.loadDocsFn = func(context.Context, []int64) ([]domain.SearchDocument, error) { return nil, dbDown }
		},
		"complete events": func(f *searchFixture) {
			f.repo.completeFn = func(context.Context, []int64) error { return dbDown }
		},
		"postpone events": func(f *searchFixture) {
			f.embedder.embedFn = unavailable
			f.repo.failFn = func(context.Context, []int64, string) error { return dbDown }
		},
		"ensure index before the bulk request": func(f *searchFixture) {
			f.index.ensureFn = func(context.Context) error {
				if f.index.ensureCalls == 2 {
					return fmt.Errorf("%w: connection refused", domain.ErrUnavailable)
				}
				return nil
			}
		},
		"ensure index before the next claim": func(f *searchFixture) {
			f.index.ensureFn = func(context.Context) error {
				if f.index.ensureCalls > 2 {
					return fmt.Errorf("%w: connection refused", domain.ErrUnavailable)
				}
				return nil
			}
		},
	} {
		t.Run("failure stops the pass: "+name, func(t *testing.T) {
			f, _ := searchQueueFixture(250, 0)
			breakPass(f)
			run(t, f, func(t *testing.T, _ func()) {
				if f.repo.claimCalls != 1 {
					t.Fatalf("claims = %d, want 1 before the tick", f.repo.claimCalls)
				}
			})
		})
	}
}
