package ai

import (
	"context"
	"strings"
	"testing"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

func TestSummaryOrganizationProse(t *testing.T) {
	for _, example := range []string{
		"направить письмо компании [ORG_ABCDEFGHIJKL_1]",
		"передать документы организации [ORG_ABCDEFGHIJKL_1]",
		"обсудить с фондом [ORG_ABCDEFGHIJKL_1]",
		"получить письмо от компании [ORG_ABCDEFGHIJKL_1]",
		"от [LEGAL_ABCDEFGHIJKL_2] получено подтверждение",
	} {
		if !strings.Contains(systemPrompt, example) {
			t.Errorf("missing example %q", example)
		}
	}
	client := pseudonymTestClient(t, testMaxChars, func(content string) map[string]string {
		tokens := pseudonymToken.FindAllString(content, -1)
		if len(tokens) != 2 || !strings.HasPrefix(tokens[0], "[ORG_") || !strings.HasPrefix(tokens[1], "[LEGAL_") {
			t.Errorf("unexpected markers %v", tokens)
			return nil
		}
		return map[string]string{
			"topic":          "от фонда " + tokens[0],
			"agreements":     "для фонда «" + tokens[0] + "»",
			"next_step":      "от компании ООО «" + tokens[1] + "»",
			"open_questions": tokens[0],
		}
	})
	got, err := client.AnalyzeChat(t.Context(), usecase.AnalyzeChatInput{Messages: []domain.Message{msg(1, domain.MessageDirectionIn, "Фонд Маяк и ООО «Радуга»", baseTime)}})
	if err != nil || got.Topic != "от фонда «Маяк»" || got.Agreements != "для фонда «Маяк»" || got.NextStep != "от ООО «Радуга»" || got.OpenQuestions != "Маяк" {
		t.Fatalf("got %+v, err %v", got, err)
	}
}

func TestOrganizationToolArgumentsRemainLiteral(t *testing.T) {
	session := scriptedSession(t, func(_ string, sent []assistantMessage) map[string]any {
		token := pseudonymToken.FindString(*sent[len(sent)-1].Content)
		return toolCallReply("c", "search_chats", `{"query":"от фонда `+token+`"}`)
	})
	got := mustChat(t, session, userMessage("Фонд Маяк"))
	if len(got.ToolCalls) != 1 || got.ToolCalls[0].Arguments != `{"query":"от фонда Маяк"}` {
		t.Errorf("unexpected arguments %+v", got.ToolCalls)
	}
}

func TestNeutralOrganizationLabelInProseOnly(t *testing.T) {
	for _, label := range []string{"организация", "некоммерческая организация"} {
		session := scriptedSession(t)
		input := label + " „Радужный Штрих“"
		p := session.pseudonyms
		p.recognizer = assistantRecognizer(func(_ context.Context, texts []string) ([][]Entity, error) {
			return [][]Entity{{{End: len(input), Kind: "ORG"}}, nil}, nil
		})
		fields := []string{input, "компания Маяк"}
		if _, err := p.mask(t.Context(), fields); err != nil {
			t.Fatal(err)
		}
		org := pseudonymToken.FindString(fields[0])
		company := pseudonymToken.FindString(fields[1])
		if fields[0] != label+" „"+org+"“" || org == "" || company == "" {
			t.Fatal(fields)
		}
		p.onlySent(strings.Join(fields, " "))
		for _, tc := range []struct{ input, want string }{
			{"Компания " + org, "Организация «Радужный Штрих»"},
			{"от компании „" + org + "“ и компании " + company, "от организации „Радужный Штрих“ и компании «Маяк»"},
			{"в КОМПАНИЮ " + org, "в ОРГАНИЗАЦИЮ «Радужный Штрих»"},
			{"с компанией " + org, "с организацией «Радужный Штрих»"},
		} {
			got := p.restoreFields(t.Context(), nil, []string{tc.input}, nil)
			if got[0] != tc.want || session.restoreReply(tc.input, false) != tc.want {
				t.Errorf("%q restored as %q, want %q", tc.input, got[0], tc.want)
			}
		}
		if got := session.restoreReply(`{"query":"компания `+org+`"}`, true); got != `{"query":"компания Радужный Штрих"}` {
			t.Errorf("changed tool query: %s", got)
		}
	}
}

func TestLegalNameAfterWordEndingInLegalForm(t *testing.T) {
	for _, tc := range []struct{ prefix, form, name string }{
		{"Подписано ", "ООО ", "Маяк"},
		{"Согласовано ", "ИП ", "Иванов"},
		{"Передано ", "ООО ", "Маяк"},
	} {
		text := tc.prefix + tc.form + tc.name
		t.Run(text, func(t *testing.T) {
			check := func(p *pseudonymiser, full, bare string) {
				t.Helper()
				if full != tc.prefix+"[LEGAL_"+p.prefix+"_1]" || bare != "[ORG_"+p.prefix+"_2]" || p.restore(full) != text || p.restore(bare) != tc.name {
					t.Errorf("unexpected masking %q, %q", full, bare)
				}
			}
			p, err := newPseudonymiser()
			if err != nil {
				t.Fatal(err)
			}
			fields := []string{text, tc.name}
			if _, err := p.mask(t.Context(), fields); err != nil {
				t.Fatal(err)
			}
			check(p, fields[0], fields[1])
			session := scriptedSession(t)
			masked, err := session.maskMessages(t.Context(), []domain.AssistantMessage{userMessage(text), userMessage(tc.name)})
			if err != nil {
				t.Fatal(err)
			}
			check(session.pseudonyms, *masked[0].Content, *masked[1].Content)
		})
	}
}

func TestLegalNameAndBareRepeat(t *testing.T) {
	for _, form := range []string{"ООО", "ПАО", "АО", "ЗАО", "ИП", "АНО", "НКО"} {
		t.Run(form, func(t *testing.T) {
			full := form + " «Синие Холмы»"
			p, err := newPseudonymiser()
			if err != nil {
				t.Fatal(err)
			}
			p.recognizer = assistantRecognizer(func(_ context.Context, texts []string) ([][]Entity, error) {
				return [][]Entity{nil, {{Start: len("компания "), End: len(texts[1]) - len("»"), Kind: "ORG"}}, nil}, nil
			})
			texts := []string{"Синие Холмы", "компания " + full, full}
			if _, err := p.mask(t.Context(), texts); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(texts[0], "[ORG_") || !strings.HasPrefix(texts[2], "[LEGAL_") || texts[1] != "компания "+texts[2] || p.kinds[form] != "" {
				t.Fatalf("wrong markers %v", texts)
			}
			if p.restore(texts[0]) != "Синие Холмы" || p.restore(texts[2]) != full {
				t.Fatal("wrong restoration")
			}
			for _, fake := range []string{strings.Replace(texts[2], "LEGAL", "ORG", 1), strings.ToLower(texts[2]), "[" + texts[2] + "]"} {
				if p.restore(fake) != concealedValue {
					t.Errorf("accepted %q", fake)
				}
			}
		})
	}
}

func TestGenericOrganizationContext(t *testing.T) {
	for _, label := range []string{"компании", "фонд", "школе", "университета", "министерством", "ассоциацию", "организация"} {
		for _, name := range []string{"Маяк", "«Маяк»"} {
			text := label + " " + name
			for _, entities := range [][]Entity{nil, {{End: len(text), Kind: "ORG"}}, {{End: len(text), Kind: "ORG", Start: len(label) + 1}}} {
				p, err := newPseudonymiser()
				if err != nil {
					t.Fatal(err)
				}
				got := p.maskSpans(text, p.detect(text, entities))
				want := label + " " + strings.Replace(name, "Маяк", "[ORG_"+p.prefix+"_1]", 1)
				if got != want || p.restore(got) != text {
					t.Errorf("%q: got %q, want %q", text, got, want)
				}
			}
		}
	}
}

func TestAssistantOrganizationInstructions(t *testing.T) {
	session := scriptedSession(t, func(body string, sent []assistantMessage) map[string]any {
		if len(sent) != 2 || !strings.Contains(*sent[0].Content, organizationInstructions) || strings.Contains(body, "Маяк") || strings.Contains(body, "Радуга") {
			t.Error("missing instructions or unmasked names")
			return textReply("error")
		}
		tokens := pseudonymToken.FindAllString(*sent[1].Content, -1)
		if len(tokens) != 2 || !strings.HasPrefix(tokens[0], "[ORG_") || !strings.HasPrefix(tokens[1], "[LEGAL_") {
			t.Error("unexpected markers")
			return textReply("error")
		}
		return textReply("От компании " + tokens[0] + " и от " + tokens[1] + " получено подтверждение.")
	})
	got := mustChat(t, session, userMessage("компания «Маяк» и АНО «Радуга»"))
	if got.Content != "От компании «Маяк» и от АНО «Радуга» получено подтверждение." {
		t.Errorf("result %q", got.Content)
	}
}
