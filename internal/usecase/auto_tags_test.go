package usecase_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type autoTagChatRepo struct {
	*genChatRepo
	list  func(context.Context, int64, int64) ([]domain.Tag, error)
	apply func(context.Context, int64, int64, int64, []domain.Tag) error
}

func (r autoTagChatRepo) ListAutoTagCandidates(ctx context.Context, companyID, chatID int64) ([]domain.Tag, error) {
	return r.list(ctx, companyID, chatID)
}

func (r autoTagChatRepo) ApplyAutoTags(ctx context.Context, companyID, chatID, messageID int64, tags []domain.Tag) error {
	return r.apply(ctx, companyID, chatID, messageID, tags)
}

func TestSummaryAutoTagsUseScopedCatalogueAndAnalyzedMessage(t *testing.T) {
	env := newGenEnv()
	ctx := domain.WithAuthClaims(t.Context(), domain.AuthClaims{CompanyID: genCompanyID, Role: domain.RoleOwner})
	billing := domain.Tag{ID: 30, CompanyID: genCompanyID, Name: "Оплата", Slug: "оплата", Color: domain.TagColorBlue}
	personal := domain.Tag{ID: 31, CompanyID: genCompanyID, Name: "Личный чат", Slug: domain.PersonalChatTagSlug}
	foreign := domain.Tag{ID: 32, CompanyID: genOtherCompanyID, Name: "Чужой тег", Slug: "чужой-тег"}
	repeated := billing
	repeated.Name = "Дубликат"
	invalid := domain.Tag{CompanyID: genCompanyID, Name: "Без идентификатора", Slug: "без-идентификатора"}
	catalogue := []domain.Tag{billing, foreign, repeated, invalid, personal}
	want := []domain.Tag{billing, personal}
	listCalls, assignments := 0, 0
	repo := autoTagChatRepo{
		genChatRepo: env.chats,
		list: func(gotCtx context.Context, companyID, chatID int64) ([]domain.Tag, error) {
			if gotCtx != ctx || companyID != genCompanyID || chatID != genChatID {
				t.Fatalf("unexpected catalogue scope: company=%d chat=%d", companyID, chatID)
			}
			listCalls++
			if listCalls > 1 {
				return nil, nil
			}
			return catalogue, nil
		},
		apply: func(gotCtx context.Context, companyID, chatID, messageID int64, tags []domain.Tag) error {
			if gotCtx != ctx || companyID != genCompanyID || chatID != genChatID || messageID != 11 {
				t.Fatalf("unexpected assignment scope: company=%d chat=%d message=%d", companyID, chatID, messageID)
			}
			if !slices.Equal(tags, want) {
				t.Fatalf("assigned catalogue snapshots %+v, want %+v", tags, want)
			}
			assignments++
			return nil
		},
	}
	// Storage order uses the internal ID in timestamp ties, whereas AI history uses Telegram order.
	messages := env.messages.byChat[genChatID]
	messages[2].SentAt = messages[1].SentAt
	messages[2].TelegramMessageID = messages[1].TelegramMessageID - 2
	env.summarizer.fn = func(index int, in usecase.AnalyzeChatInput) (*usecase.AIAnalysisResult, error) {
		result := genResult()
		result.SuggestedTagIDs = []int64{31, -1, 32, 30, 31, 999}
		if listCalls == 1 {
			if !slices.Equal(in.AvailableTags, want) {
				t.Fatalf("AI call %d saw tags %+v, want %+v", index, in.AvailableTags, want)
			}
			in.AvailableTags[0].Name = "Изменённое имя"
		} else if len(in.AvailableTags) != 0 {
			t.Fatalf("AI call %d received previously assigned tags: %+v", index, in.AvailableTags)
		}
		return &result, nil
	}
	analysis := &genAnalysisHandler{}
	uc := usecase.NewChatSummaryUsecaseWithAI(env.summaries, repo, env.accounts, env.messages, env.summarizer, analysis, 50)

	for _, force := range []bool{true, false, true} {
		if _, err := uc.Generate(ctx, genCompanyID, genChatID, force); err != nil {
			t.Fatalf("Generate(force=%t): %v", force, err)
		}
	}
	if listCalls != 2 || assignments != 1 || env.summarizer.calls() != 2 {
		t.Fatalf("catalogue reads=%d, assignments=%d, provider calls=%d", listCalls, assignments, env.summarizer.calls())
	}
	if calls := analysis.snapshot(); len(calls) != 2 || len(calls[0].res.AlertTypes) != 1 || len(calls[0].res.SuggestedTagIDs) != 0 {
		t.Fatalf("unexpected analysis handler calls: %+v", calls)
	}
}

func TestSummaryAutoTagFailuresDoNotPreventBuiltinAnalysis(t *testing.T) {
	for _, tc := range []struct {
		name    string
		listErr error
	}{
		{name: "catalogue read", listErr: errors.New("synthetic catalogue failure")},
		{name: "assignment write"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newGenEnv()
			tag := domain.Tag{ID: 30, CompanyID: genCompanyID, Name: "Оплата", Slug: "оплата"}
			applyCalls := 0
			repo := autoTagChatRepo{
				genChatRepo: env.chats,
				list: func(context.Context, int64, int64) ([]domain.Tag, error) {
					return []domain.Tag{tag}, tc.listErr
				},
				apply: func(context.Context, int64, int64, int64, []domain.Tag) error {
					applyCalls++
					return errors.New("synthetic assignment failure")
				},
			}
			env.summarizer.fn = func(_ int, in usecase.AnalyzeChatInput) (*usecase.AIAnalysisResult, error) {
				if tc.listErr != nil && len(in.AvailableTags) != 0 {
					t.Fatalf("provider received tags after a failed read: %+v", in.AvailableTags)
				}
				result := genResult()
				result.SuggestedTagIDs = []int64{tag.ID}
				return &result, nil
			}
			analysis := &genAnalysisHandler{}
			uc := usecase.NewChatSummaryUsecaseWithAI(env.summaries, repo, env.accounts, env.messages, env.summarizer, analysis, 50)
			if _, err := uc.Generate(t.Context(), genCompanyID, genChatID, true); err != nil {
				t.Fatalf("Generate: %v", err)
			}
			if calls := analysis.snapshot(); len(calls) != 1 || len(calls[0].res.AlertTypes) != 1 {
				t.Fatalf("expected built-in analysis: %+v", calls)
			}
			want := 1
			if tc.listErr != nil {
				want = 0
			}
			if applyCalls != want {
				t.Fatalf("assignment calls=%d, want %d", applyCalls, want)
			}
		})
	}
}

func TestSummaryAutoTagsStopBeforeProviderOnAccessReassignment(t *testing.T) {
	env := newGenEnv()
	employeeID := int64(42)
	account := env.accounts.accounts[genAccountID]
	account.EmployeeID = employeeID
	env.accounts.accounts[genAccountID] = account
	ctx := domain.WithAuthClaims(t.Context(), domain.AuthClaims{
		CompanyID: genCompanyID, EmployeeID: &employeeID, Role: domain.RoleManager,
	})
	repo := autoTagChatRepo{
		genChatRepo: env.chats,
		list: func(context.Context, int64, int64) ([]domain.Tag, error) {
			account.EmployeeID++
			env.accounts.accounts[genAccountID] = account
			return []domain.Tag{{ID: 30, CompanyID: genCompanyID, Name: "Оплата", Slug: "оплата"}}, nil
		},
		apply: func(context.Context, int64, int64, int64, []domain.Tag) error {
			t.Fatal("assignments were attempted after access was revoked")
			return nil
		},
	}
	uc := usecase.NewChatSummaryUsecaseWithAI(env.summaries, repo, env.accounts, env.messages, env.summarizer, nil, 50)
	if summary, err := uc.Generate(ctx, genCompanyID, genChatID, true); summary != nil || !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected access denial, got %+v, %v", summary, err)
	}
	if env.summarizer.calls() != 0 {
		t.Fatal("provider was called after access was revoked")
	}
}
