package usecase

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
)

const (
	// При единственном источнике сохраняем прежнюю шкалу оценок.
	searchRRFK             = 60
	searchHybridK          = 1
	searchHybridTextWeight = 0.25
	// Кандидатов из индекса на один список: min(limit*3, 100).
	searchCandidatesPerResult = 3
	searchMaxCandidates       = 100

	// Таймауты поиска (RFC 09, «Таймауты и внешние отказы»).
	searchQueryEmbedTimeout = 5 * time.Second
	searchIndexQueryTimeout = 5 * time.Second

	// Параметры воркера индексации.
	searchIndexerBatchSize       = 100
	searchIndexerLease           = 2 * time.Minute
	searchIndexerEmbedTimeout    = 30 * time.Second
	searchIndexerBulkTimeout     = 30 * time.Second
	searchIndexSetupTimeout      = 30 * time.Second
	defaultSearchIndexerInterval = 5 * time.Second

	// Предел запросов эмбеддингов на пачку: вся пачка, пробы и деление отклонённых частей.
	searchIndexerMaxEmbedRequests = 32
	// Столько разных текстов по одному провайдер должен отклонить, чтобы сбой считался общим.
	searchIndexerEmbedProbes = 2
)

// SearchAccountLister — узкий контракт чтения текущих аккаунтов сотрудника.
type SearchAccountLister interface {
	ListByEmployee(ctx context.Context, companyID, employeeID int64) ([]domain.Account, error)
}

// SearchUsecase — поиск по сообщениям (RFC 09): валидация, RBAC, выбор режима
// и деградация, RRF-слияние, сборка выдачи из PostgreSQL, фоновая индексация
// outbox и переиндексация компании.
type SearchUsecase struct {
	repo     SearchRepository
	accounts SearchAccountLister
	index    MessageSearchIndex // nil — OpenSearch выключен
	embedder EmbeddingClient    // nil — эмбеддинги выключены
	logs     SearchAccessLogRepository
}

// NewSearchUsecase создаёт usecase поиска. index == nil выключает полнотекстовый
// и векторный поиск, embedder == nil — векторный. Typed-nil приводится к nil.
func NewSearchUsecase(repo SearchRepository, accounts SearchAccountLister, index MessageSearchIndex, embedder EmbeddingClient) *SearchUsecase {
	if isNilDependency(index) {
		index = nil
	}
	if isNilDependency(embedder) {
		embedder = nil
	}
	return &SearchUsecase{repo: repo, accounts: accounts, index: index, embedder: embedder}
}

// SetAccessLogRepository подключает журнал доступа. Без него поиск с claims
// возвращает ошибку. Вызывается при сборке приложения, до обработки запросов.
func (u *SearchUsecase) SetAccessLogRepository(logs SearchAccessLogRepository) {
	u.logs = logs
}

// Search ищет сообщения компании. Режим auto деградирует hybrid → fulltext →
// postgres и помечает это degraded; явные режимы при отключённом бэкенде
// возвращают ErrUnavailable, а ошибки бэкенда — как есть. Items никогда не nil.
// Непустая выдача по запросу с claims возвращается только после записи в журнал доступа.
func (u *SearchUsecase) Search(ctx context.Context, companyID int64, q domain.MessageSearchQuery) (domain.MessageSearchResult, error) {
	q, err := normalizeMessageSearchQuery(companyID, q)
	if err != nil {
		return domain.MessageSearchResult{}, err
	}
	manager, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return domain.MessageSearchResult{}, err
	}
	if err := u.requireSearchBackends(q.Mode); err != nil {
		return domain.MessageSearchResult{}, err
	}
	if isNilDependency(u.repo) {
		return domain.MessageSearchResult{}, errors.New("search repository is not configured")
	}
	claims, authenticated := domain.AuthClaimsFrom(ctx)
	if authenticated && isNilDependency(u.logs) {
		return domain.MessageSearchResult{}, errors.New("search access log repository is not configured")
	}
	if manager != nil {
		// Менеджер ищет только по своим аккаунтам, как в /chats.
		q.EmployeeID = manager
	}

	result, err := u.searchMessages(ctx, companyID, q)
	if err != nil {
		return domain.MessageSearchResult{}, err
	}
	if authenticated {
		if err := u.recordSearchAccess(ctx, claims, result.Items); err != nil {
			return domain.MessageSearchResult{}, err
		}
	}
	return result, nil
}

// recordSearchAccess записывает в журнал доступа уникальные чаты выдачи. Пустая
// выдача не записывается. Текст запроса в журнал и ошибки не попадает.
func (u *SearchUsecase) recordSearchAccess(ctx context.Context, claims domain.AuthClaims, items []domain.MessageSearchItem) error {
	if len(items) == 0 {
		return nil
	}
	chatIDs := make([]int64, len(items))
	for i, item := range items {
		chatIDs[i] = item.ChatID
	}
	slices.Sort(chatIDs)
	chatIDs = slices.Compact(chatIDs)
	if err := u.logs.RecordMessageSearch(ctx, claims.CompanyID, claims.UserID, chatIDs); err != nil {
		if errors.Is(err, domain.ErrForbidden) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("record message search access: %w", err)
		}
		// Остальные классы ошибок журнала не должны выглядеть как отказ поиска (503).
		return fmt.Errorf("record message search access: %v", err)
	}
	return nil
}

// searchMessages выполняет проверенный запрос в выбранном режиме. q.EmployeeID
// для менеджера уже заменён им самим.
func (u *SearchUsecase) searchMessages(ctx context.Context, companyID int64, q domain.MessageSearchQuery) (domain.MessageSearchResult, error) {
	accountIDs, err := u.allowedSearchAccounts(ctx, companyID, q)
	if err != nil {
		return domain.MessageSearchResult{}, err
	}
	if accountIDs != nil && len(accountIDs) == 0 {
		mode, degraded := u.plannedSearchMode(q.Mode)
		return domain.MessageSearchResult{ModeUsed: mode, Degraded: degraded, Items: []domain.MessageSearchItem{}}, nil
	}

	filter := domain.MessageSearchFilter{
		CompanyID:  companyID,
		AccountIDs: accountIDs,
		ChatID:     q.ChatID,
		From:       q.From,
		To:         q.To,
	}
	// Индекс может хранить документы, добавленные до подтверждения тега.
	// В режиме без индекса сам PostgreSQL исключает личные чаты до LIMIT.
	if u.index != nil {
		excluded, err := u.repo.ListPersonalChatIDs(ctx, companyID)
		if err != nil {
			return domain.MessageSearchResult{}, fmt.Errorf("list personal chats for search: %w", err)
		}
		if q.ChatID != nil && slices.Contains(excluded, *q.ChatID) {
			mode, degraded := u.plannedSearchMode(q.Mode)
			return domain.MessageSearchResult{ModeUsed: mode, Degraded: degraded, Items: []domain.MessageSearchItem{}}, nil
		}
		filter.ExcludedChatIDs = excluded
	}
	k := min(q.Limit*searchCandidatesPerResult, searchMaxCandidates)

	switch q.Mode {
	case domain.SearchModeFulltext:
		hits, err := u.fulltextHits(ctx, q.Query, filter, k)
		if err != nil {
			return domain.MessageSearchResult{}, err
		}
		return u.rankedResult(ctx, companyID, q, filter, domain.SearchModeFulltext, false, hits)
	case domain.SearchModeVector:
		hits, err := u.vectorHits(ctx, q.Query, filter, k)
		if err != nil {
			return domain.MessageSearchResult{}, err
		}
		return u.rankedResult(ctx, companyID, q, filter, domain.SearchModeVector, false, hits)
	case domain.SearchModeHybrid:
		textHits, err := u.fulltextHits(ctx, q.Query, filter, k)
		if err != nil {
			return domain.MessageSearchResult{}, err
		}
		vectorHits, err := u.vectorHits(ctx, q.Query, filter, k)
		if err != nil {
			return domain.MessageSearchResult{}, err
		}
		return u.rankedResult(ctx, companyID, q, filter, domain.SearchModeHybrid, false, textHits, vectorHits)
	default:
		return u.searchAuto(ctx, companyID, q, filter, k)
	}
}

// searchAuto: без индекса — PostgreSQL; сбой полнотекстового запроса — PostgreSQL;
// без эмбеддингов, при сбое эмбеддинга запроса или kNN — fulltext; иначе hybrid.
func (u *SearchUsecase) searchAuto(ctx context.Context, companyID int64, q domain.MessageSearchQuery, filter domain.MessageSearchFilter, k int) (domain.MessageSearchResult, error) {
	if u.index == nil {
		return u.searchPostgres(ctx, companyID, q, filter)
	}
	textHits, err := u.fulltextHits(ctx, q.Query, filter, k)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return domain.MessageSearchResult{}, ctxErr
		}
		slog.Warn("Message search degraded to PostgreSQL", "company_id", companyID, "error", err)
		return u.searchPostgres(ctx, companyID, q, filter)
	}
	if u.embedder == nil {
		return u.rankedResult(ctx, companyID, q, filter, domain.SearchModeFulltext, true, textHits)
	}
	vectorHits, err := u.vectorHits(ctx, q.Query, filter, k)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return domain.MessageSearchResult{}, ctxErr
		}
		slog.Warn("Message search degraded to full-text", "company_id", companyID, "error", err)
		return u.rankedResult(ctx, companyID, q, filter, domain.SearchModeFulltext, true, textHits)
	}
	return u.rankedResult(ctx, companyID, q, filter, domain.SearchModeHybrid, false, textHits, vectorHits)
}

// normalizeMessageSearchQuery проверяет запрос и подставляет значения по умолчанию.
func normalizeMessageSearchQuery(companyID int64, q domain.MessageSearchQuery) (domain.MessageSearchQuery, error) {
	if companyID <= 0 {
		return q, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	q.Query = strings.TrimSpace(q.Query)
	if q.Query == "" {
		return q, fmt.Errorf("%w: search query is required", domain.ErrValidation)
	}
	if !utf8.ValidString(q.Query) || strings.ContainsRune(q.Query, 0) {
		return q, fmt.Errorf("%w: search query must be valid UTF-8 text", domain.ErrValidation)
	}
	if utf8.RuneCountInString(q.Query) > domain.MaxSearchQueryRunes {
		return q, fmt.Errorf("%w: search query must be at most %d characters", domain.ErrValidation, domain.MaxSearchQueryRunes)
	}
	if q.Mode == "" {
		q.Mode = domain.SearchModeAuto
	} else if !q.Mode.Valid() {
		return q, fmt.Errorf("%w: invalid search mode '%s'", domain.ErrValidation, q.Mode)
	}
	if q.AccountID != nil && *q.AccountID <= 0 {
		return q, fmt.Errorf("%w: invalid account_id", domain.ErrValidation)
	}
	if q.EmployeeID != nil && *q.EmployeeID <= 0 {
		return q, fmt.Errorf("%w: invalid employee_id", domain.ErrValidation)
	}
	if q.ChatID != nil && *q.ChatID <= 0 {
		return q, fmt.Errorf("%w: invalid chat_id", domain.ErrValidation)
	}
	q.From = normalizeUTCDayStart(q.From)
	q.To = normalizeUTCDayStart(q.To)
	if q.From != nil && q.To != nil && q.From.After(*q.To) {
		return q, fmt.Errorf("%w: from cannot be after to", domain.ErrValidation)
	}
	if q.Limit == 0 {
		q.Limit = domain.DefaultSearchLimit
	} else if q.Limit < 0 || q.Limit > domain.MaxSearchLimit {
		return q, fmt.Errorf("%w: limit must be between 1 and %d", domain.ErrValidation, domain.MaxSearchLimit)
	}
	return q, nil
}

// requireSearchBackends проверяет, что явный режим обеспечен настроенными бэкендами.
func (u *SearchUsecase) requireSearchBackends(mode domain.SearchMode) error {
	switch mode {
	case domain.SearchModeFulltext:
		if u.index == nil {
			return fmt.Errorf("%w: full-text search is not configured", domain.ErrUnavailable)
		}
	case domain.SearchModeVector, domain.SearchModeHybrid:
		if u.index == nil {
			return fmt.Errorf("%w: search index is not configured", domain.ErrUnavailable)
		}
		if u.embedder == nil {
			return fmt.Errorf("%w: embeddings are not configured", domain.ErrUnavailable)
		}
	}
	return nil
}

// plannedSearchMode — режим, который был бы использован при исправных бэкендах;
// нужен для ответа без обращения к ним.
func (u *SearchUsecase) plannedSearchMode(mode domain.SearchMode) (domain.SearchMode, bool) {
	if mode != domain.SearchModeAuto {
		return mode, false
	}
	switch {
	case u.index == nil:
		return domain.SearchModePostgres, true
	case u.embedder == nil:
		return domain.SearchModeFulltext, true
	default:
		return domain.SearchModeHybrid, false
	}
}

// allowedSearchAccounts возвращает nil, если поиск идёт по всей компании, и
// непустой или пустой срез аккаунтов, если он ограничен. Пустой срез означает,
// что доступных аккаунтов нет. q.EmployeeID для менеджера уже заменён им самим.
func (u *SearchUsecase) allowedSearchAccounts(ctx context.Context, companyID int64, q domain.MessageSearchQuery) ([]int64, error) {
	var allowed []int64
	if q.EmployeeID != nil {
		if isNilDependency(u.accounts) {
			return nil, errors.New("account repository is not configured")
		}
		employeeID := *q.EmployeeID
		accounts, err := u.accounts.ListByEmployee(ctx, companyID, employeeID)
		if err != nil {
			return nil, fmt.Errorf("list employee accounts: %w", err)
		}
		allowed = make([]int64, 0, len(accounts))
		for _, acc := range accounts {
			if acc.ID > 0 && acc.CompanyID == companyID && acc.EmployeeID == employeeID {
				allowed = append(allowed, acc.ID)
			}
		}
		slices.Sort(allowed)
		allowed = slices.Compact(allowed)
	}
	if q.AccountID != nil {
		if allowed != nil && !slices.Contains(allowed, *q.AccountID) {
			return []int64{}, nil
		}
		allowed = []int64{*q.AccountID}
	}
	return allowed, nil
}

// fulltextHits выполняет полнотекстовый запрос к индексу с таймаутом.
func (u *SearchUsecase) fulltextHits(ctx context.Context, query string, filter domain.MessageSearchFilter, k int) ([]domain.SearchHit, error) {
	searchCtx, cancel := context.WithTimeout(ctx, searchIndexQueryTimeout)
	defer cancel()
	hits, err := u.index.SearchFulltext(searchCtx, query, filter, k)
	if err != nil {
		return nil, searchBackendError(ctx, "full-text search", err)
	}
	return hits, nil
}

func (u *SearchUsecase) embedQuery(ctx context.Context, query string) ([]float32, bool, error) {
	if client, ok := u.embedder.(queryEmbedder); ok {
		return client.EmbedQuery(ctx, query)
	}
	if guard, ok := u.embedder.(interface {
		EmbeddingQueryRedacted(context.Context, string) (bool, error)
	}); ok {
		redacted, err := guard.EmbeddingQueryRedacted(ctx, query)
		if err != nil || redacted {
			return nil, redacted, err
		}
	}
	vectors, err := u.embedder.Embed(ctx, []string{query})
	if err != nil || len(vectors) != 1 {
		return nil, false, err
	}
	return vectors[0], false, nil
}

// vectorHits строит эмбеддинг запроса и выполняет kNN-запрос, каждый шаг — со своим таймаутом.
func (u *SearchUsecase) vectorHits(ctx context.Context, query string, filter domain.MessageSearchFilter, k int) ([]domain.SearchHit, error) {
	embedCtx, cancelEmbed := context.WithTimeout(ctx, searchQueryEmbedTimeout)
	vector, redacted, err := u.embedQuery(embedCtx, query)
	cancelEmbed()
	if err != nil {
		return nil, searchBackendError(ctx, "embed search query", err)
	}
	// Вектор одного заменителя одинаков для разных контактов.
	if redacted {
		return []domain.SearchHit{}, nil
	}
	if len(vector) == 0 {
		return nil, fmt.Errorf("%w: embedding provider returned no vector for the search query", domain.ErrBadGateway)
	}

	searchCtx, cancelSearch := context.WithTimeout(ctx, searchIndexQueryTimeout)
	defer cancelSearch()
	hits, err := u.index.SearchVector(searchCtx, vector, filter, k)
	if err != nil {
		return nil, searchBackendError(ctx, "vector search", err)
	}
	return hits, nil
}

// searchBackendError сохраняет классификацию адаптера, а истечение собственного
// таймаута usecase (родительский ctx жив) помечает как ErrUnavailable.
func searchBackendError(ctx context.Context, op string, err error) error {
	if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) &&
		!errors.Is(err, domain.ErrUnavailable) && !errors.Is(err, domain.ErrBadGateway) {
		return fmt.Errorf("%w: %s timed out: %w", domain.ErrUnavailable, op, err)
	}
	return fmt.Errorf("%s: %w", op, err)
}

// В гибридном режиме первым передаётся полнотекстовый список, вторым —
// векторный. Совпадение отдельных слов не должно вытеснять лучший ответ
// по смыслу. Ранг отсчитывается с 1 по уникальным кандидатам списка.
func mergeSearchHitsRRF(hybrid bool, lists ...[]domain.SearchHit) []domain.SearchHit {
	scores := make(map[int64]float64)
	for i, list := range lists {
		k, weight := searchRRFK, 1.0
		if hybrid {
			k = searchHybridK
			if i == 0 {
				weight = searchHybridTextWeight
			}
		}
		seen := make(map[int64]struct{}, len(list))
		rank := 0
		for _, hit := range list {
			if hit.MessageID <= 0 {
				continue
			}
			if _, dup := seen[hit.MessageID]; dup {
				continue
			}
			seen[hit.MessageID] = struct{}{}
			rank++
			scores[hit.MessageID] += weight / float64(k+rank)
		}
	}
	merged := make([]domain.SearchHit, 0, len(scores))
	for id, score := range scores {
		merged = append(merged, domain.SearchHit{MessageID: id, Score: score})
	}
	slices.SortFunc(merged, func(a, b domain.SearchHit) int {
		if order := cmp.Compare(b.Score, a.Score); order != 0 {
			return order
		}
		return cmp.Compare(b.MessageID, a.MessageID)
	})
	return merged
}

func searchSeparator(r rune) bool {
	return r != '-' && r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

// Анализатор может вернуть совпадение только по домену или части адреса.
func containsSearchAddress(text, address string) bool {
	if strings.HasPrefix(address, "@") {
		// Сохраняем @ внутри слова, чтобы не принять домен почты за имя.
		for token := range strings.FieldsFuncSeq(text, func(r rune) bool {
			return r != '@' && r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
		}) {
			if strings.EqualFold(token, address) {
				return true
			}
		}
		return false
	}
	for field := range strings.FieldsFuncSeq(text, func(r rune) bool {
		return searchSeparator(r) && !unicode.IsMark(r) && !strings.ContainsRune("@.!#$%&'*+/=?^{}\x60|~", r)
	}) {
		if strings.EqualFold(strings.TrimRight(field, ".!?"), address) {
			return true
		}
	}
	return false
}

// Проверяем исходный текст до обрезки сниппета. Код может быть частью
// вопроса, но ТН-123 не должен совпасть с ТН-1234 или ТН-123-А.
func exactSearchMatch(query string) (matches func(string) bool, hasCode bool) {
	phrase := strings.ToLower(query)
	codes := make(map[string]struct{})
	for token := range strings.FieldsFuncSeq(phrase, searchSeparator) {
		if strings.Contains(token, "-") && !strings.HasPrefix(token, "-") && !strings.HasSuffix(token, "-") && strings.ContainsFunc(token, unicode.IsDigit) {
			codes[token] = struct{}{}
		}
	}
	return func(text string) bool {
		text = strings.ToLower(text)
		if len(codes) > 0 {
			for token := range strings.FieldsFuncSeq(text, searchSeparator) {
				if _, ok := codes[token]; ok {
					return true
				}
			}
		}
		for start := 0; phrase != "" && start < len(text); {
			i := strings.Index(text[start:], phrase)
			if i < 0 {
				break
			}
			i += start
			before, _ := utf8.DecodeLastRuneInString(text[:i])
			after, _ := utf8.DecodeRuneInString(text[i+len(phrase):])
			if searchSeparator(before) && searchSeparator(after) {
				return true
			}
			start = i + 1
		}
		return false
	}, len(codes) > 0
}

// Lucene cosinesimil возвращает (1 + cos) / 2. Порог и допустимое
// отставание от лидера калибруются отдельно для каждой модели.
func hybridThresholds(embedder EmbeddingClient) (floor, gap, ambiguousFloor float64) {
	named, ok := embedder.(interface{ EmbeddingModel() string })
	if !ok {
		return 0, 0, 0
	}
	model := strings.ToLower(strings.TrimSpace(named.EmbeddingModel()))
	switch strings.TrimSuffix(model, ":latest") {
	case "bge-m3", "baai/bge-m3":
		return 0.78, 0.06, 0.81
	case "paraphrase-multilingual-minilm-l12-v2", "sentence-transformers/paraphrase-multilingual-minilm-l12-v2":
		return 0.70, 0.075, 0.75
	}
	return 0, 0, 0
}

// RRF учитывает только место в списке. Для отсева слабых соседей
// проверяем исходные оценки kNN, включая случай пустого fulltext.
func hybridCandidates(embedder EmbeddingClient, query string, allowed map[int64]domain.MessageSearchItem, text, vector []domain.SearchHit) map[int64]bool {
	floor, gap, ambiguousFloor := hybridThresholds(embedder)
	if floor == 0 {
		return nil
	}
	var textLeader, vectorLeader int64
	for _, hit := range text {
		if _, ok := allowed[hit.MessageID]; ok {
			textLeader = hit.MessageID
			break
		}
	}
	var best, second float64
	for _, hit := range vector {
		if _, ok := allowed[hit.MessageID]; !ok {
			continue
		}
		if hit.MessageID == vectorLeader {
			best = max(best, hit.Score)
		} else if vectorLeader == 0 || hit.Score > best {
			second = best
			vectorLeader, best = hit.MessageID, hit.Score
		} else {
			second = max(second, hit.Score)
		}
	}
	if vectorLeader == 0 {
		return nil
	}
	// У короткого запроса без текстовых совпадений два близких результата
	// могут оказаться случайными соседями. Одиночный ответ не штрафуем.
	const epsilon = 1e-7 // _score в Lucene хранится в одинарной точности.
	short := len(strings.FieldsFunc(query, searchSeparator)) <= 2
	if short && textLeader == 0 && second > 0 && best-second+epsilon < 0.05 {
		floor = ambiguousFloor
	}
	keep := make(map[int64]bool, len(vector))
	for _, hit := range vector {
		minScore := floor
		// Для короткого запроса одно общее слово может дать ложного лидера.
		if !short && hit.MessageID == vectorLeader && vectorLeader == textLeader {
			minScore -= 0.03
		}
		if hit.Score+epsilon >= max(minScore, best-gap) {
			keep[hit.MessageID] = true
		}
	}
	return keep
}

// rankedResult сливает списки кандидатов и собирает выдачу из PostgreSQL.
func (u *SearchUsecase) rankedResult(ctx context.Context, companyID int64, q domain.MessageSearchQuery, filter domain.MessageSearchFilter, mode domain.SearchMode, degraded bool, lists ...[]domain.SearchHit) (domain.MessageSearchResult, error) {
	hybrid := mode == domain.SearchModeHybrid && len(lists) == 2 && len(lists[0]) > 0 && len(lists[1]) > 0
	ranked := mergeSearchHitsRRF(hybrid, lists...)
	items := make([]domain.MessageSearchItem, 0, len(ranked))
	if len(ranked) > 0 {
		ids := make([]int64, len(ranked))
		for i, hit := range ranked {
			ids[i] = hit.MessageID
		}
		rows, err := u.repo.LoadMessagesForSearch(ctx, companyID, ids)
		if err != nil {
			return domain.MessageSearchResult{}, fmt.Errorf("load search results: %w", err)
		}
		byID := make(map[int64]domain.MessageSearchItem, len(rows))
		for _, row := range rows {
			if searchItemAllowed(row, filter) {
				byID[row.MessageID] = row
			}
		}
		var candidates map[int64]bool
		if mode == domain.SearchModeHybrid && len(lists) == 2 && len(lists[1]) > 0 {
			candidates = hybridCandidates(u.embedder, q.Query, byID, lists[0], lists[1])
		}
		address := ""
		if mode == domain.SearchModeHybrid && len(lists) == 2 && len(lists[1]) == 0 &&
			strings.Contains(q.Query, "@") && !strings.ContainsFunc(q.Query, unicode.IsSpace) {
			address = strings.Trim(q.Query, "<>()[],;: \".!?")
		}
		var exact func(string) bool
		var hasCode bool
		if hybrid || candidates != nil {
			exact, hasCode = exactSearchMatch(q.Query)
		}
		// Короткие слова (например, НДС) проходят фильтр без бонуса RRF.
		bonus := hybrid && (hasCode || utf8.RuneCountInString(q.Query) >= 4)
		for _, hit := range ranked {
			item, ok := byID[hit.MessageID]
			if !ok {
				continue
			}
			if address != "" && !containsSearchAddress(item.Snippet, address) {
				continue
			}
			// Точные совпадения сохраняем и за пределами векторного top-k.
			// Если есть код, близость по смыслу не заменяет его совпадение.
			matched := exact != nil && exact(item.Snippet)
			if candidates != nil && !matched && (hasCode || !candidates[hit.MessageID]) {
				continue
			}
			item.Score = hit.Score
			if bonus && matched {
				item.Score++
			}
			items = append(items, item)
		}
		if hybrid {
			slices.SortFunc(items, func(a, b domain.MessageSearchItem) int {
				if order := cmp.Compare(b.Score, a.Score); order != 0 {
					return order
				}
				return cmp.Compare(b.MessageID, a.MessageID)
			})
		}
		if len(items) > q.Limit {
			clear(items[q.Limit:])
			items = items[:q.Limit:q.Limit]
		}
		for i := range items {
			items[i] = finishSearchItem(items[i])
		}
	}
	return domain.MessageSearchResult{ModeUsed: mode, Degraded: degraded, Items: items}, nil
}

// searchPostgres — деградация auto-режима: поиск подстроки в PostgreSQL,
// score = 1/(60 + rank) по порядку выдачи.
func (u *SearchUsecase) searchPostgres(ctx context.Context, companyID int64, q domain.MessageSearchQuery, filter domain.MessageSearchFilter) (domain.MessageSearchResult, error) {
	rows, err := u.repo.SearchMessagesFallback(ctx, companyID, q)
	if err != nil {
		return domain.MessageSearchResult{}, fmt.Errorf("search messages in PostgreSQL: %w", err)
	}
	items := make([]domain.MessageSearchItem, 0, min(q.Limit, len(rows)))
	for _, row := range rows {
		if len(items) == q.Limit {
			break
		}
		if !searchItemAllowed(row, filter) {
			continue
		}
		row.Score = 1 / float64(searchRRFK+len(items)+1)
		items = append(items, finishSearchItem(row))
	}
	return domain.MessageSearchResult{ModeUsed: domain.SearchModePostgres, Degraded: true, Items: items}, nil
}

// searchItemAllowed повторно проверяет строку выдачи по фильтру запроса, чтобы
// устаревший или некорректный ответ индекса не расширил выдачу.
func searchItemAllowed(item domain.MessageSearchItem, f domain.MessageSearchFilter) bool {
	if slices.Contains(f.ExcludedChatIDs, item.ChatID) {
		return false
	}
	if f.AccountIDs != nil && !slices.Contains(f.AccountIDs, item.AccountID) {
		return false
	}
	if f.ChatID != nil && item.ChatID != *f.ChatID {
		return false
	}
	sentAt := item.SentAt.UTC()
	if f.From != nil && sentAt.Before(*f.From) {
		return false
	}
	if f.To != nil && !sentAt.Before(f.To.AddDate(0, 0, 1)) {
		return false
	}
	return true
}

func finishSearchItem(item domain.MessageSearchItem) domain.MessageSearchItem {
	item.Snippet = searchSnippet(item.Snippet)
	item.SentAt = item.SentAt.UTC()
	return item
}

// searchSnippet возвращает первые domain.SearchSnippetRunes символов текста,
// не разрезая многобайтовые символы.
func searchSnippet(text string) string {
	runes := 0
	for i := range text {
		if runes == domain.SearchSnippetRunes {
			return text[:i]
		}
		runes++
	}
	return text
}

// Reindex ставит все сообщения компании в очередь индексации. Только owner;
// без настроенного индекса — ErrUnavailable.
func (u *SearchUsecase) Reindex(ctx context.Context, companyID int64) (domain.ReindexResult, error) {
	if companyID <= 0 {
		return domain.ReindexResult{}, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if err := requireOwner(ctx, companyID); err != nil {
		return domain.ReindexResult{}, err
	}
	if u.index == nil {
		return domain.ReindexResult{}, fmt.Errorf("%w: search index is not configured", domain.ErrUnavailable)
	}
	if isNilDependency(u.repo) {
		return domain.ReindexResult{}, errors.New("search repository is not configured")
	}
	queued, err := u.repo.EnqueueCompanyMessages(ctx, companyID)
	if err != nil {
		return domain.ReindexResult{}, fmt.Errorf("enqueue company messages for search: %w", err)
	}
	return domain.ReindexResult{Queued: queued}, nil
}

// EnsureIndex создаёт поисковый индекс, если его нет. Без индекса — no-op.
// Ошибка не фатальна: поиск деградирует, воркер повторяет проверку для каждой
// пачки, поэтому индекс, удалённый при работающем сервере, создаётся заново.
func (u *SearchUsecase) EnsureIndex(ctx context.Context) error {
	if u.index == nil {
		return nil
	}
	setupCtx, cancel := context.WithTimeout(ctx, searchIndexSetupTimeout)
	defer cancel()
	if err := u.index.EnsureIndex(setupCtx); err != nil {
		return searchBackendError(ctx, "ensure search index", err)
	}
	return nil
}

// RunIndexer — единственный воркер outbox индексации. Первый проход сразу,
// затем по тикеру interval (<= 0 — 5s) до ctx.Done(). Полные пачки
// обрабатываются подряд без ожидания тика (см. searchBatchResult.next).
// Без индекса сразу возвращается.
func (u *SearchUsecase) RunIndexer(ctx context.Context, interval time.Duration) {
	if u.index == nil {
		return
	}
	if interval <= 0 {
		interval = defaultSearchIndexerInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		u.drainSearchOutbox(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// searchIndexerPass — состояние одного прохода воркера, то есть пачек между тиками.
type searchIndexerPass struct {
	// embedOutage — общий сбой эмбеддингов: пачка не получила ни одного вектора.
	// До конца прохода провайдер больше не вызывается, чтобы его таймауты не
	// задерживали полнотекстовую индексацию.
	embedOutage error
}

// searchBatchResult — итог обработки одной пачки.
type searchBatchResult struct {
	claimed int
	// next: следующую пачку можно брать сразу. Пачка полная и обработана без
	// ошибок либо сбоили только эмбеддинги, а все события были новыми: отложенное
	// новое событие становится повтором, поэтому такие пачки заканчиваются.
	next bool
}

func (u *SearchUsecase) drainSearchOutbox(ctx context.Context) {
	var pass searchIndexerPass
	for ctx.Err() == nil {
		batch, err := u.processOutboxBatch(ctx, &pass)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("Search indexer batch failed", "events", batch.claimed, "error", err)
			}
		} else if batch.claimed > 0 {
			slog.Debug("Search indexer processed batch", "events", batch.claimed)
		}
		if !batch.next {
			return
		}
	}
}

// ProcessOutboxBatch обрабатывает одну пачку: проверяет наличие индекса, арендует
// события, индексирует документы и закрывает события. Если индекс создать не
// удалось, события не арендуются. События без документа или с пустым текстом
// удаляются. Документы без вектора из-за сбоя эмбеддингов индексируются только
// для полнотекстового поиска, а их события остаются в очереди (FailOutbox).
// Возвращает число взятых событий; ошибка означает полный или частичный сбой.
// Внутренний вызов: контекст с claims отклоняется ErrForbidden.
func (u *SearchUsecase) ProcessOutboxBatch(ctx context.Context) (int, error) {
	batch, err := u.processOutboxBatch(ctx, &searchIndexerPass{})
	return batch.claimed, err
}

func (u *SearchUsecase) processOutboxBatch(ctx context.Context, pass *searchIndexerPass) (searchBatchResult, error) {
	var result searchBatchResult
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if _, authenticated := domain.AuthClaimsFrom(ctx); authenticated {
		return result, domain.ErrForbidden
	}
	if u.index == nil {
		return result, fmt.Errorf("%w: search index is not configured", domain.ErrUnavailable)
	}
	if isNilDependency(u.repo) {
		return result, errors.New("search repository is not configured")
	}
	if err := u.EnsureIndex(ctx); err != nil {
		return result, err
	}

	events, err := u.repo.ClaimOutboxBatch(ctx, searchIndexerBatchSize, searchIndexerLease)
	if err != nil {
		return result, fmt.Errorf("claim search outbox batch: %w", err)
	}
	if len(events) == 0 {
		return result, nil
	}
	result.claimed = len(events)

	eventIDsByMessage := make(map[int64][]int64, len(events))
	messageIDs := make([]int64, 0, len(events))
	allEventIDs := make([]int64, 0, len(events))
	allNew := true
	for _, ev := range events {
		if _, ok := eventIDsByMessage[ev.MessageID]; !ok {
			messageIDs = append(messageIDs, ev.MessageID)
		}
		eventIDsByMessage[ev.MessageID] = append(eventIDsByMessage[ev.MessageID], ev.ID)
		allEventIDs = append(allEventIDs, ev.ID)
		allNew = allNew && ev.Attempts == 0
	}

	docs, err := u.repo.LoadSearchDocuments(ctx, messageIDs)
	if err != nil {
		err = fmt.Errorf("load search documents: %w", err)
		return result, errors.Join(err, u.failSearchEvents(ctx, allEventIDs, "load documents", err))
	}

	indexDocs := make([]domain.SearchDocument, 0, len(docs))
	indexEventIDs := make([]int64, 0, len(events))
	indexed := make(map[int64]struct{}, len(docs))
	for _, doc := range docs {
		ids, requested := eventIDsByMessage[doc.MessageID]
		if !requested || strings.TrimSpace(doc.Text) == "" {
			continue
		}
		if _, dup := indexed[doc.MessageID]; dup {
			continue
		}
		indexed[doc.MessageID] = struct{}{}
		doc.Embedding = nil
		indexDocs = append(indexDocs, doc)
		indexEventIDs = append(indexEventIDs, ids...)
	}

	var errs []error
	skippedEventIDs := make([]int64, 0, len(events))
	for _, ev := range events {
		if _, ok := indexed[ev.MessageID]; !ok {
			skippedEventIDs = append(skippedEventIDs, ev.ID)
		}
	}
	if len(skippedEventIDs) > 0 {
		if err := u.repo.CompleteOutbox(ctx, skippedEventIDs); err != nil {
			errs = append(errs, fmt.Errorf("complete skipped search events: %w", err))
		}
	}
	fullBatch := len(events) >= searchIndexerBatchSize
	if len(indexDocs) == 0 {
		result.next = fullBatch && len(errs) == 0
		return result, errors.Join(errs...)
	}

	embedErr := u.embedSearchBatch(ctx, pass, indexDocs)
	if err := ctx.Err(); err != nil {
		return result, errors.Join(append(errs, err)...)
	}

	// Пока строились эмбеддинги, индекс могли удалить: bulk-запрос создал бы его
	// сам, с динамическим маппингом.
	if err := u.EnsureIndex(ctx); err != nil {
		errs = append(errs, err, embedErr, u.failSearchEvents(ctx, indexEventIDs, "ensure index", err))
		return result, errors.Join(errs...)
	}
	bulkCtx, cancel := context.WithTimeout(ctx, searchIndexerBulkTimeout)
	defer cancel()
	// Подтверждение могло произойти во время эмбеддинга или EnsureIndex.
	// Все события остаются на повтор, если область видимости проверить не удалось.
	hidden, err := u.personalSearchDocuments(bulkCtx, searchDocumentRefs(indexDocs))
	if err != nil {
		errs = append(errs, err, embedErr, u.failSearchEvents(ctx, indexEventIDs, "check personal chats", err))
		return result, errors.Join(errs...)
	}
	indexDocs = slices.DeleteFunc(indexDocs, func(doc domain.SearchDocument) bool { return hidden[doc.MessageID] })
	if len(indexDocs) != 0 {
		if err := u.index.IndexDocuments(bulkCtx, indexDocs); err != nil {
			err = searchBackendError(ctx, "index search documents", err)
			errs = append(errs, err, embedErr, u.failSearchEvents(ctx, indexEventIDs, "index documents", err))
			return result, errors.Join(errs...)
		}
	}

	// Закрываем пропущенные личные и полностью проиндексированные рабочие
	// сообщения. Остальные остаются в очереди для повторного построения векторов.
	doneEventIDs := make([]int64, 0, len(indexEventIDs))
	for _, event := range events {
		if hidden[event.MessageID] {
			doneEventIDs = append(doneEventIDs, event.ID)
		}
	}
	pendingEventIDs := make([]int64, 0)
	withoutVector := 0
	for _, doc := range indexDocs {
		if u.embedder != nil && doc.Embedding == nil {
			if embedErr == nil {
				// Пока шли повторы, чат успели пометить личным и снова открыть.
				embedErr = errors.New("search document became eligible after embedding")
			}
			withoutVector++
			pendingEventIDs = append(pendingEventIDs, eventIDsByMessage[doc.MessageID]...)
			continue
		}
		doneEventIDs = append(doneEventIDs, eventIDsByMessage[doc.MessageID]...)
	}
	if len(doneEventIDs) > 0 {
		if err := u.repo.CompleteOutbox(ctx, doneEventIDs); err != nil {
			errs = append(errs, fmt.Errorf("complete indexed search events: %w", err))
		}
	}
	if err := u.failSearchEvents(ctx, pendingEventIDs, "embed documents", embedErr); err != nil {
		errs = append(errs, err)
	}
	result.next = fullBatch && len(errs) == 0 && (embedErr == nil || allNew)
	if withoutVector > 0 {
		errs = append(errs, fmt.Errorf("partial success: %d of %d documents indexed without vectors: %w", withoutVector, len(indexDocs), embedErr))
	}
	return result, errors.Join(errs...)
}

func searchDocumentRefs(docs []domain.SearchDocument) []*domain.SearchDocument {
	refs := make([]*domain.SearchDocument, len(docs))
	for i := range docs {
		refs[i] = &docs[i]
	}
	return refs
}

// Каждая проверка получает актуальные данные отдельно по каждой компании.
// Кэш не переживает запрос к внешнему сервису.
func (u *SearchUsecase) personalSearchDocuments(ctx context.Context, docs []*domain.SearchDocument) (map[int64]bool, error) {
	chats := make(map[int64][]int64)
	hidden := make(map[int64]bool)
	for _, doc := range docs {
		ids, ok := chats[doc.CompanyID]
		if !ok {
			var err error
			ids, err = u.repo.ListPersonalChatIDs(ctx, doc.CompanyID)
			if err != nil {
				return nil, fmt.Errorf("check personal chats before indexing: %w", err)
			}
			chats[doc.CompanyID] = ids
		}
		if slices.Contains(ids, doc.ChatID) {
			hidden[doc.MessageID] = true
		}
	}
	return hidden, nil
}

func (u *SearchUsecase) workingSearchDocuments(ctx context.Context, docs []*domain.SearchDocument) ([]*domain.SearchDocument, error) {
	hidden, err := u.personalSearchDocuments(ctx, docs)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(docs, func(doc *domain.SearchDocument) bool { return hidden[doc.MessageID] }), nil
}

// embedSearchBatch строит векторы пачки с учётом состояния прохода: после общего
// сбоя провайдер до конца прохода не вызывается, документы остаются без векторов.
func (u *SearchUsecase) embedSearchBatch(ctx context.Context, pass *searchIndexerPass, docs []domain.SearchDocument) error {
	if pass.embedOutage != nil {
		return fmt.Errorf("embeddings skipped until the next pass: %w", pass.embedOutage)
	}
	err := u.embedSearchDocuments(ctx, docs)
	if err != nil && !slices.ContainsFunc(docs, func(doc domain.SearchDocument) bool { return doc.Embedding != nil }) {
		pass.embedOutage = err
	}
	return err
}

// embedSearchDocuments записывает векторы в документы в пределах общего таймаута.
// Если провайдер отклонил пачку, пробы — запросы с одним самым коротким текстом —
// отличают общий сбой (например, неверный ключ) от отклонённых текстов. Отклонены
// searchIndexerEmbedProbes разных текстов или других нет — обход прекращается.
// После успешной пробы остальные тексты делятся пополам в ширину, чтобы без
// вектора остались только отклонённые. Отказ провайдера, таймаут, отмена или
// предел запросов прекращают обход; уже полученные векторы сохраняются. Ошибка
// означает, что хотя бы один документ остался без вектора.
// Тексты документов не пустые. Без эмбеддингов — no-op.
func (u *SearchUsecase) embedSearchDocuments(ctx context.Context, docs []domain.SearchDocument) error {
	const op = "embed search documents"
	if u.embedder == nil {
		return nil
	}
	embedCtx, cancel := context.WithTimeout(ctx, searchIndexerEmbedTimeout)
	defer cancel()

	// С момента загрузки документов и закрытия пропущенных событий чат
	// могли подтвердить как личный. Проверяем и первую отправку, и повторы.
	rest, err := u.workingSearchDocuments(embedCtx, searchDocumentRefs(docs))
	if err != nil || len(rest) == 0 {
		return err
	}
	batchErr := u.embedSearchPart(embedCtx, rest)
	if batchErr == nil {
		return nil
	}
	if !searchTextsRejected(batchErr) || len(rest) == 1 {
		return searchBackendError(ctx, op, batchErr)
	}

	requests := 1
	probed := false
	var rejected error
	for range searchIndexerEmbedProbes {
		rest, err = u.workingSearchDocuments(embedCtx, rest)
		if err != nil {
			return err
		}
		if len(rest) == 0 {
			break
		}
		probe := shortestSearchDocument(rest)
		err = u.embedSearchPart(embedCtx, rest[probe:probe+1])
		requests++
		if err == nil {
			probed = true
			rest = slices.Delete(rest, probe, probe+1)
			break
		}
		if !searchTextsRejected(err) {
			return searchBackendError(ctx, op, err)
		}
		// Отклонённый текст, в том числе его повторы, в этой пачке больше не отправляется.
		rejected = searchBackendError(ctx, op, err)
		text := strings.TrimSpace(rest[probe].Text)
		rest = slices.DeleteFunc(rest, func(doc *domain.SearchDocument) bool { return strings.TrimSpace(doc.Text) == text })
	}
	if !probed {
		return rejected
	}

	for parts := halveSearchDocuments(rest); len(parts) > 0; {
		part, err := u.workingSearchDocuments(embedCtx, parts[0])
		if err != nil {
			return err
		}
		parts = parts[1:]
		if len(part) == 0 {
			continue
		}
		if requests == searchIndexerMaxEmbedRequests {
			return fmt.Errorf("%s: stopped after %d requests: %w", op, requests, batchErr)
		}
		err = u.embedSearchPart(embedCtx, part)
		requests++
		switch {
		case err == nil:
		case !searchTextsRejected(err):
			return searchBackendError(ctx, op, err)
		case len(part) == 1:
			rejected = searchBackendError(ctx, op, err)
		default:
			parts = append(parts, halveSearchDocuments(part)...)
		}
	}
	return rejected
}

// searchTextsRejected отличает отклонённый запрос, который имеет смысл делить,
// от отказа провайдера.
func searchTextsRejected(err error) bool {
	return errors.Is(err, domain.ErrBadGateway) && !errors.Is(err, domain.ErrUnavailable)
}

// shortestSearchDocument возвращает индекс самого короткого в символах текста,
// при равенстве — первого.
func shortestSearchDocument(docs []*domain.SearchDocument) int {
	shortest, shortestRunes := 0, utf8.RuneCountInString(docs[0].Text)
	for i, doc := range docs {
		if runes := utf8.RuneCountInString(doc.Text); runes < shortestRunes {
			shortest, shortestRunes = i, runes
		}
	}
	return shortest
}

// halveSearchDocuments делит документы на непустые половины.
func halveSearchDocuments(docs []*domain.SearchDocument) [][]*domain.SearchDocument {
	switch len(docs) {
	case 0:
		return nil
	case 1:
		return [][]*domain.SearchDocument{docs}
	}
	half := len(docs) / 2
	return [][]*domain.SearchDocument{docs[:half], docs[half:]}
}

// embedSearchPart выполняет один запрос эмбеддингов. При ошибке документы части
// остаются без векторов; после таймаута или отмены запрос не отправляется.
func (u *SearchUsecase) embedSearchPart(ctx context.Context, docs []*domain.SearchDocument) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	texts := make([]string, len(docs))
	for i, doc := range docs {
		texts[i] = doc.Text
	}
	vectors, err := u.embedder.Embed(ctx, texts)
	if err != nil {
		return err
	}
	if len(vectors) != len(docs) {
		return fmt.Errorf("%w: embedding provider returned %d vectors for %d documents", domain.ErrBadGateway, len(vectors), len(docs))
	}
	for _, vector := range vectors {
		if len(vector) == 0 {
			return fmt.Errorf("%w: embedding provider returned an empty vector", domain.ErrBadGateway)
		}
	}
	for i, doc := range docs {
		doc.Embedding = vectors[i]
	}
	return nil
}

// failSearchEvents откладывает события с причиной без текста внешней ошибки:
// в last_error попадает только этап и класс сбоя.
func (u *SearchUsecase) failSearchEvents(ctx context.Context, ids []int64, stage string, cause error) error {
	if len(ids) == 0 {
		return nil
	}
	if err := u.repo.FailOutbox(ctx, ids, searchFailureReason(stage, cause)); err != nil {
		return fmt.Errorf("record failed search events: %w", err)
	}
	return nil
}

func searchFailureReason(stage string, err error) string {
	switch {
	case errors.Is(err, domain.ErrBadGateway):
		return stage + ": invalid backend response"
	case errors.Is(err, domain.ErrUnavailable), errors.Is(err, context.DeadlineExceeded):
		return stage + ": backend unavailable"
	case errors.Is(err, domain.ErrValidation):
		return stage + ": validation error"
	default:
		return stage + ": failed"
	}
}
