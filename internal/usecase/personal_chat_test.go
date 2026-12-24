package usecase_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type personalChatTestRepo struct {
	*genChatRepo
	personal bool
	count    int
	counts   int
}

func (r *personalChatTestRepo) IsConfirmedPersonalChat(_ context.Context, companyID, chatID int64) (bool, error) {
	if companyID != genCompanyID || chatID != genChatID {
		return false, domain.ErrForbidden
	}
	return r.personal, nil
}

func (r *personalChatTestRepo) CountConfirmedPersonalMessages(_ context.Context, companyID, chatID int64) (int, error) {
	if companyID != genCompanyID || chatID != genChatID {
		return 0, domain.ErrForbidden
	}
	r.counts++
	return r.count, nil
}

type personalAutoTagTestRepo struct {
	*personalChatTestRepo
}

func (r personalAutoTagTestRepo) ListAutoTagCandidates(context.Context, int64, int64) ([]domain.Tag, error) {
	r.personal = true
	return nil, nil
}

func (r personalAutoTagTestRepo) ApplyAutoTags(context.Context, int64, int64, int64, []domain.Tag) error {
	return errors.New("unexpected auto tag assignment")
}

func TestPersonalChatSummaryAttemptsAreHiddenOrForbiddenUntilCorrected(t *testing.T) {
	env := newGenEnv()
	cached := genStoreSummary(env, 12)
	chats := &personalChatTestRepo{genChatRepo: env.chats, personal: true}
	analysis := &genAnalysisHandler{}
	u := usecase.NewChatSummaryUsecaseWithAI(env.summaries, chats, env.accounts, env.messages, env.summarizer, analysis, 50)

	if summary, err := u.Generate(t.Context(), genCompanyID, genChatID, false); summary != nil || !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("generate confirmed personal chat: summary=%+v error=%v", summary, err)
	}
	if summary, err := u.GetByChatID(t.Context(), genCompanyID, genChatID); summary != nil || !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("read confirmed personal summary: summary=%+v error=%v", summary, err)
	}
	if err := u.Upsert(t.Context(), genCompanyID, cached); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("edit confirmed personal summary: %v", err)
	}
	result := genResult()
	if err := u.ApplyAnalysisResult(t.Context(), genCompanyID, genChatID, &result); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("apply analysis to a confirmed personal chat: %v", err)
	}
	if writes, _ := env.summaries.snapshot(); env.summarizer.calls() != 0 || env.messages.calls() != 0 || len(analysis.snapshot()) != 0 || len(writes) != 0 {
		t.Fatal("confirmed personal chat reached history, provider, analysis handler, or persistence")
	}

	chats.personal = false
	if summary, err := u.GetByChatID(t.Context(), genCompanyID, genChatID); err != nil || summary == nil || summary.Topic != cached.Topic {
		t.Fatalf("read working summary after correction: summary=%+v error=%v", summary, err)
	}
	if _, err := u.Generate(t.Context(), genCompanyID, genChatID, true); err != nil {
		t.Fatalf("regenerate summary after correction: %v", err)
	}
	if writes, _ := env.summaries.snapshot(); env.summarizer.calls() != 1 || len(analysis.snapshot()) != 1 || len(writes) != 1 {
		t.Fatal("working chat analysis did not resume")
	}
}

func TestPersonalChatConfirmationDuringAnalysisDoesNotExposeSummaryOrApplyEffects(t *testing.T) {
	for _, phase := range []string{"catalogue lookup", "provider call"} {
		t.Run(phase, func(t *testing.T) {
			env := newGenEnv()
			chats := &personalChatTestRepo{genChatRepo: env.chats}
			var repository usecase.ChatRepository = chats
			wantProviderCalls := 0
			if phase == "catalogue lookup" {
				repository = personalAutoTagTestRepo{chats}
			} else {
				wantProviderCalls = 1
				env.summarizer.fn = func(int, usecase.AnalyzeChatInput) (*usecase.AIAnalysisResult, error) {
					chats.personal = true
					result := genResult()
					return &result, nil
				}
			}
			analysis := &genAnalysisHandler{}
			u := usecase.NewChatSummaryUsecaseWithAI(env.summaries, repository, env.accounts, env.messages, env.summarizer, analysis, 50)
			if summary, err := u.Generate(t.Context(), genCompanyID, genChatID, true); summary != nil || !errors.Is(err, domain.ErrForbidden) {
				t.Fatalf("generate while personal state changes: summary=%+v error=%v", summary, err)
			}
			if writes, _ := env.summaries.snapshot(); len(writes) != 0 || len(analysis.snapshot()) != 0 || env.summarizer.calls() != wantProviderCalls {
				t.Fatal("privacy guard failed at transition")
			}
		})
	}
}

type personalHistoryTestRepo struct {
	messages []domain.Message
	onList   func()
	calls    int
}

func (r *personalHistoryTestRepo) Create(context.Context, domain.Message) (int64, error) {
	return 0, errors.New("unexpected message creation")
}

func (r *personalHistoryTestRepo) ListByChat(context.Context, int64, int64, int, int) ([]domain.Message, error) {
	r.calls++
	if r.onList != nil {
		r.onList()
	}
	return r.messages, nil
}

func TestPersonalChatAnalyticsOnlySuppliesHistoryCount(t *testing.T) {
	env := newGenEnv()
	history := &personalHistoryTestRepo{messages: env.messages.byChat[genChatID]}
	chats := &personalChatTestRepo{genChatRepo: env.chats, personal: true, count: len(history.messages)}
	u := usecase.NewMessageUsecase(history, chats, env.accounts)
	checkRedacted := func() {
		t.Helper()
		result, err := u.Analytics(t.Context(), genCompanyID, genChatID)
		if err != nil || result == nil || result.ChatID != genChatID || result.TotalMessages != len(history.messages) ||
			result.MessagesIn != 0 || result.MessagesOut != 0 || result.ResponseCount != 0 ||
			result.FirstMessageAt != nil || result.LastMessageAt != nil || result.AwaitingReplySince != nil ||
			result.DailyActivity == nil || len(result.DailyActivity) != 0 {
			t.Fatalf("personal chat analytics: result=%+v error=%v", result, err)
		}
	}

	checkRedacted()
	if history.calls != 0 || chats.counts != 1 {
		t.Fatalf("personal metrics read message bodies: history=%d counts=%d", history.calls, chats.counts)
	}
	if rows, err := u.ListByChat(t.Context(), genCompanyID, genChatID, 10, 0); err != nil || len(rows) != len(history.messages) {
		t.Fatalf("personal history is unavailable: rows=%d error=%v", len(rows), err)
	}

	chats.personal = false
	history.onList = func() { chats.personal = true }
	checkRedacted()
	if history.calls != 2 || chats.counts != 2 {
		t.Fatalf("in-flight personal confirmation did not redact metrics: history=%d counts=%d", history.calls, chats.counts)
	}
}

func TestPersonalChatAlertRestrictions(t *testing.T) {
	env := newGenEnv()
	chats := &personalChatTestRepo{genChatRepo: env.chats, personal: true}
	service := domain.AlertTypePersonalChat
	ownerQueries := 0
	repo := alertRepoStub{
		create: func(context.Context, domain.Alert) (int64, error) {
			t.Fatal("an ordinary alert was created for personal chat")
			return 0, nil
		},
		listByCompany: func(_ context.Context, companyID int64, filter domain.AlertFilter) ([]domain.Alert, error) {
			if companyID != genCompanyID || filter.Type == nil || *filter.Type != service {
				t.Fatalf("invalid service alert filter: company=%d filter=%+v", companyID, filter)
			}
			ownerQueries++
			return []domain.Alert{{Type: service}}, nil
		},
	}
	uc := usecase.NewAlertUsecase(repo, chats, env.accounts)
	if id, err := uc.Create(t.Context(), domain.Alert{CompanyID: genCompanyID, ChatID: genChatID, Type: domain.AlertTypeNoReply}); id != 0 || err != nil {
		t.Fatalf("ordinary alert on personal: id=%d error=%v", id, err)
	}
	if _, err := uc.Create(t.Context(), domain.Alert{CompanyID: genCompanyID, ChatID: genChatID, Type: service}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("service alert accepted by ordinary create: %v", err)
	}
	analysis := genResult()
	analysis.ClientReplyState = usecase.ClientReplyClosed
	analysis.AnalyzedMessageID = 12
	if err := uc.ApplyAIAnalysis(t.Context(), genCompanyID, genChatID, &analysis); err != nil {
		t.Fatalf("personal analysis was not ignored: %v", err)
	}
	owner := domain.WithAuthClaims(t.Context(), domain.AuthClaims{CompanyID: genCompanyID, Role: domain.RoleOwner})
	managerID := int64(21)
	manager := domain.WithAuthClaims(t.Context(), domain.AuthClaims{
		CompanyID: genCompanyID, Role: domain.RoleManager, EmployeeID: &managerID,
	})
	if alerts, err := uc.ListByCompany(owner, genCompanyID, domain.AlertFilter{Type: &service}); err != nil || len(alerts) != 1 {
		t.Fatalf("owner cannot read service alerts: alerts=%+v error=%v", alerts, err)
	}
	if _, err := uc.ListByCompany(manager, genCompanyID, domain.AlertFilter{Type: &service}); !errors.Is(err, domain.ErrForbidden) || ownerQueries != 1 {
		t.Fatalf("manager reached service alerts: queries=%d error=%v", ownerQueries, err)
	}
}
