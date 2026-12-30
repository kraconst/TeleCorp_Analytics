package usecase

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
)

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
