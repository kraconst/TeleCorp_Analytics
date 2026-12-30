package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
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
