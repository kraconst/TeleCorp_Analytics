package usecase

import (
	"context"
	"errors"
	"fmt"

	"github.com/kraconst/GO_server/internal/domain"
)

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
