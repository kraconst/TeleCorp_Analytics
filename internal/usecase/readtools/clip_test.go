package readtools

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
)

// cutInside ставит value так, чтобы предел limit пришёлся после visible символов
// value: clipText показывает limit-1 символов и многоточие.
func cutInside(t *testing.T, value string, visible, limit int) (filler, text string) {
	t.Helper()
	size := limit - 1 - visible - 1
	if size < 10 {
		t.Fatalf("limit %d is too small", limit)
	}
	filler = "слово " + strings.Repeat("в", size-6)
	return filler, filler + " " + value + " " + strings.Repeat("г", 20)
}

func TestClipDoesNotLeavePartialValues(t *testing.T) {
	for name, tc := range map[string]struct {
		value string
		keep  string // какая часть value может остаться
	}{
		"phone":                   {"+7 999 123-45-67", ""},
		"phone in brackets":       {"+7 (999) 123 45 67", ""},
		"phone with dots":         {"8.999.123. 45.67", ""},
		"phone with exotic space": {"+7\u00a0999\u202f123\u2011\u200b45−67", ""},
		"phone after a label":     {"тел:+7 999 123-45-67", ""},
		"email":                   {"anna.kotova+work@mail.example.com", ""},
		"username":                {"@anna_kotova_1990", ""},
		"link":                    {"https://t.me/anna_kotova", ""},
		"name":                    {"Константин", ""},
		"company":                 {"ООО «Ромашка и партнёры»", "ООО"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, limit := range []int{maxReasonRunes, maxSnippetRunes, maxSummaryRunes, maxMessageRunes} {
				for visible := 1; visible < utf8.RuneCountInString(tc.value); visible++ {
					filler, text := cutInside(t, tc.value, visible, limit)
					got, cut := clipText(text, limit)
					allowed := got == filler+"…" || tc.keep != "" && got == filler+" "+tc.keep+"…"
					if !cut || !allowed {
						t.Fatalf("limit %d, %d visible: tail %q is left", limit, visible, strings.TrimPrefix(got, filler))
					}
				}
			}
		})
	}
}

func TestClipKeepsWholeValues(t *testing.T) {
	for name, tc := range map[string]struct {
		value   string
		visible int
		want    string
	}{
		"first name stays, part of the surname does not": {"Иван Петров", len([]rune("Иван Пет")), "Иван"},
		"whole phone before the next word":               {"+7 999 123-45-67 звоните", len([]rune("+7 999 123-45-67 зво")), "+7 999 123-45-67"},
		"cut right after a word":                         {"Иван Петров", len([]rune("Иван")), "Иван"},
		"closed company name":                            {"ООО «Ромашка» просит скидку", len([]rune("ООО «Ромашка» просит ск")), "ООО «Ромашка» просит"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, limit := range []int{maxSnippetRunes, maxSummaryRunes, maxMessageRunes} {
				filler, text := cutInside(t, tc.value, tc.visible, limit)
				if got, cut := clipText(text, limit); !cut || got != filler+" "+tc.want+"…" {
					t.Fatalf("limit %d: got tail %q", limit, strings.TrimPrefix(got, filler))
				}
			}
		})
	}

	exact := strings.Repeat("я", maxMessageRunes)
	if got, cut := clipText(exact, maxMessageRunes); cut || got != exact {
		t.Error("a text of the maximum length must not change")
	}
	for name, text := range map[string]string{"one word": exact + "я", "one number": strings.Repeat("+7 999 ", 200)} {
		if got, cut := clipText(text, maxMessageRunes); !cut || got != "" {
			t.Errorf("%s: got %d characters, cut = %v", name, utf8.RuneCountInString(got), cut)
		}
	}
}

// Номера без пробела между ними: отступ от одного номера не должен разрезать соседний.
func TestClipDoesNotSplitAdjacentPhones(t *testing.T) {
	phones := []string{"+7 999 123 45 67", "8 912 456 78 90", "+7 (495) 765-43-21"}
	for _, sep := range []string{"/", ",", ";", "|", ":", "доб."} {
		for count := 2; count <= len(phones); count++ {
			value := strings.Join(phones[:count], sep)
			t.Run(value, func(t *testing.T) {
				size := utf8.RuneCountInString(value)
				for _, limit := range []int{maxReasonRunes, maxSnippetRunes, maxSummaryRunes, maxMessageRunes} {
					for visible := 1; visible < size; visible++ {
						filler, text := cutInside(t, value, visible, limit)
						if got, cut := clipText(text, limit); !cut || got != filler+"…" {
							t.Fatalf("limit %d, %d visible: tail %q is left", limit, visible, strings.TrimPrefix(got, filler))
						}
					}
					filler, text := cutInside(t, value, size, limit)
					if got, cut := clipText(text, limit); !cut || got != filler+" "+value+"…" {
						t.Fatalf("limit %d: whole numbers must stay, got tail %q", limit, strings.TrimPrefix(got, filler))
					}
				}
				for visible := 1; visible <= size; visible++ {
					filler, text := cutInside(t, value, visible, domain.SearchSnippetRunes+1)
					snippet := string([]rune(text)[:domain.SearchSnippetRunes])
					if got, cut := clipSnippet(snippet); !cut || got != filler+"…" {
						t.Fatalf("snippet, %d visible: tail %q is left", visible, strings.TrimPrefix(got, filler))
					}
				}
			})
		}
	}

	// Разделитель с пробелом отделяет номера: целый первый номер остаётся.
	value := phones[0] + ", " + phones[1]
	for visible := len(phones[0]) + 2; visible < len(value); visible++ {
		filler, text := cutInside(t, value, visible, maxMessageRunes)
		if got, _ := clipText(text, maxMessageRunes); got != filler+" "+phones[0]+",…" {
			t.Fatalf("%d visible: got tail %q", visible, strings.TrimPrefix(got, filler))
		}
	}
}

// Граница сдвигается через каждую цепочку цифр. При повторном проходе уже
// проверенных цепочек этот тест занял бы минуты, а не доли секунды.
func TestClipManyAdjacentNumbersIsLinear(t *testing.T) {
	const repeats = 300_000
	for name, unit := range map[string]string{
		"short chains":    "1 1/",
		"many separators": "1 - ( - 1/(-",
	} {
		t.Run(name, func(t *testing.T) {
			text := strings.Repeat(unit, repeats) + "1 1"
			limit := utf8.RuneCountInString(text) - 1
			started := time.Now()
			got, cut := clipText(text, limit)
			if elapsed := time.Since(started); elapsed > 10*time.Second {
				t.Errorf("clipping took %s", elapsed)
			}
			if !cut || got != "" {
				t.Errorf("%d characters are left, cut = %v", utf8.RuneCountInString(got), cut)
			}
		})
	}
}

// Сниппет обрезан поиском раньше, чем попал в каталог.
func TestClipSnippetCutBySearch(t *testing.T) {
	for _, value := range []string{"+7 999 123-45-67", "anna.kotova@mail.example.com", "@anna_kotova", "Константин"} {
		for visible := 1; visible <= utf8.RuneCountInString(value); visible++ {
			// cutInside оставляет место для многоточия, а Search — нет.
			filler, text := cutInside(t, value, visible, domain.SearchSnippetRunes+1)
			snippet := string([]rune(text)[:domain.SearchSnippetRunes])
			if got, cut := clipSnippet(snippet); !cut || got != filler+"…" {
				t.Fatalf("%q, %d visible: tail %q is left", value, visible, strings.TrimPrefix(got, filler))
			}
		}
	}
	// Пробелы схлопываются после обрезки: сниппет короче предела, но всё равно разрезан.
	snippet := strings.Repeat("я  ", (domain.SearchSnippetRunes-5)/3) + " +7 9"
	if got, cut := clipSnippet(snippet); utf8.RuneCountInString(snippet) != domain.SearchSnippetRunes || !cut || !strings.HasSuffix(got, "я…") {
		t.Errorf("got %q", got)
	}
	if got, cut := clipSnippet("Позвоните +7 999 123-45-67"); cut || got != "Позвоните +7 999 123-45-67" {
		t.Errorf("a short snippet must not change, got %q", got)
	}
}

func TestToolsDoNotExposePartialPhones(t *testing.T) {
	const phone = "+7 999 123-45-67"
	w := newWorld()
	text := func(limit int) string {
		_, text := cutInside(t, phone, len("+7 999 123-45"), limit)
		return text
	}
	noPhone := func(name, value string) {
		t.Helper()
		if strings.Contains(value, "999") || strings.Contains(value, "123") {
			t.Errorf("%s exposes a part of the phone: %s", name, value)
		}
	}

	w.messages[ownChat] = []domain.Message{{ID: 1, ChatID: ownChat, Direction: domain.MessageDirectionIn, Text: text(maxMessageRunes), SentAt: baseTime}}
	w.summaries[ownChat] = &domain.ChatSummary{ChatID: ownChat, Topic: text(maxSummaryRunes), Agreements: text(maxSummaryRunes),
		NextStep: text(maxSummaryRunes), OpenQuestions: text(maxSummaryRunes), Risk: domain.RiskLow, GeneratedAt: baseTime}
	result := mustCall(t, w.catalog(), managerCtx(1, 10), ToolGetChatDetails, `{"chat_id":101}`)
	details := decodeContent[chatDetailsView](t, result)
	if !details.Truncated || !details.Messages[0].TextTruncated || details.Messages[0].Text == "" {
		t.Errorf("truncation is not reported: %s", result.Content)
	}
	noPhone(ToolGetChatDetails, string(result.Content))

	type hits struct {
		Messages []messageHitView `json:"messages"`
	}
	for name, tc := range map[string]struct {
		text   string
		reason string // начало причины
	}{
		"snippet": {text(domain.SearchSnippetRunes + 1), "Сообщение: «"},
		"reason":  {text(maxReasonRunes - len([]rune("Сообщение: «»"))), "Сообщение: «"},
		"number":  {strings.Repeat(phone+" ", 30), "Найдено сообщение"},
	} {
		w.messages[ownChat][0].Text = tc.text
		result = mustCall(t, w.catalog(), managerCtx(1, 10), ToolSearchMessages, `{"query":"а"}`)
		view := decodeContent[hits](t, result).Messages[0]
		if view.SnippetTruncated != (utf8.RuneCountInString(tc.text) > domain.SearchSnippetRunes) {
			t.Errorf("%s: snippet_truncated = %v", name, view.SnippetTruncated)
		}
		// Полный номер в коротком сниппете допустим: его скрывает адаптер LLM.
		noPhone(name+" content", strings.ReplaceAll(string(result.Content), phone, ""))
		noPhone(name+" reason", result.Chats[0].Reason)
		if !strings.HasPrefix(result.Chats[0].Reason, tc.reason) {
			t.Errorf("%s: reason = %q", name, result.Chats[0].Reason)
		}
	}
}
