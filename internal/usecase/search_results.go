package usecase

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
)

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
