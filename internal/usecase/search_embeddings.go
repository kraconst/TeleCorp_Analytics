package usecase

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
)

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
