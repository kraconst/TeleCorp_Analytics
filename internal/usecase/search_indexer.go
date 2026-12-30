package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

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
