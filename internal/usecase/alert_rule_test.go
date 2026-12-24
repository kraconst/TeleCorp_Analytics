package usecase_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type alertRuleRepoStub struct {
	alertRepoStub
	listRules    func(context.Context, int64) ([]domain.AlertRule, error)
	createRule   func(context.Context, domain.AlertRule) (*domain.AlertRule, error)
	updateRule   func(context.Context, int64, int64, domain.AlertRulePatch) (*domain.AlertRule, error)
	deleteRule   func(context.Context, int64, int64) error
	createCustom func(context.Context, int64, int64, domain.CustomAlertMatch) (int64, error)
}

func (s alertRuleRepoStub) ListAlertRules(ctx context.Context, companyID int64) ([]domain.AlertRule, error) {
	return s.listRules(ctx, companyID)
}

func (s alertRuleRepoStub) CreateAlertRule(ctx context.Context, rule domain.AlertRule) (*domain.AlertRule, error) {
	return s.createRule(ctx, rule)
}

func (s alertRuleRepoStub) UpdateAlertRule(ctx context.Context, companyID, id int64, patch domain.AlertRulePatch) (*domain.AlertRule, error) {
	return s.updateRule(ctx, companyID, id, patch)
}

func (s alertRuleRepoStub) DeleteAlertRule(ctx context.Context, companyID, id int64) error {
	return s.deleteRule(ctx, companyID, id)
}

func (s alertRuleRepoStub) CreateCustomAlert(ctx context.Context, companyID, chatID int64, match domain.CustomAlertMatch) (int64, error) {
	return s.createCustom(ctx, companyID, chatID, match)
}

func TestAlertRuleCatalogValidatesAndRestrictsAccess(t *testing.T) {
	const companyID int64 = 8
	owner := domain.WithAuthClaims(t.Context(), domain.AuthClaims{CompanyID: companyID, Role: domain.RoleOwner})
	employeeID := int64(4)
	manager := domain.WithAuthClaims(t.Context(), domain.AuthClaims{CompanyID: companyID, Role: domain.RoleManager, EmployeeID: &employeeID})
	repo := alertRuleRepoStub{
		listRules: func(ctx context.Context, company int64) ([]domain.AlertRule, error) {
			if ctx != owner || company != companyID {
				t.Fatalf("unexpected list request: %d", company)
			}
			return nil, nil
		},
		createRule: func(ctx context.Context, rule domain.AlertRule) (*domain.AlertRule, error) {
			if ctx != owner || rule.ID != 0 || rule.Revision != 0 || rule.CompanyID != companyID ||
				rule.Name != strings.Repeat("ё", 80) || rule.Condition != "Клиент просит возврат" || !rule.IsActive {
				t.Fatalf("unexpected normalized rule: %+v", rule)
			}
			rule.ID = 3
			return &rule, nil
		},
		updateRule: func(ctx context.Context, company, id int64, patch domain.AlertRulePatch) (*domain.AlertRule, error) {
			if ctx != owner || company != companyID || id != 3 || patch.IsActive == nil || *patch.IsActive ||
				patch.Name == nil || *patch.Name != "Обновлённое правило" || patch.Condition != nil {
				t.Fatalf("unexpected update request: %d, %d, %+v", company, id, patch)
			}
			return &domain.AlertRule{CompanyID: company, ID: id, Name: *patch.Name, IsActive: *patch.IsActive}, nil
		},
		deleteRule: func(_ context.Context, company, id int64) error {
			if company != companyID || id != 404 {
				t.Fatalf("unexpected delete request: %d, %d", company, id)
			}
			return domain.ErrNotFound
		},
	}
	u := usecase.NewAlertUsecase(repo, nil, nil)

	if got, err := u.ListAlertRules(owner, companyID); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("expected empty catalog, got %+v (%v)", got, err)
	}
	rule := domain.AlertRule{ID: 10, Revision: 10, CompanyID: companyID, Name: " " + strings.Repeat("ё", 80), Condition: "\tКлиент просит возврат ", IsActive: true}
	if got, err := u.CreateAlertRule(owner, rule); err != nil || got.ID != 3 {
		t.Fatalf("expected created rule, got %+v (%v)", got, err)
	}
	if _, err := u.CreateAlertRule(manager, rule); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("manager create: got %v", err)
	}
	if _, err := u.ListAlertRules(manager, companyID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("manager list: got %v", err)
	}
	if _, err := u.ListAlertRules(owner, companyID+1); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("foreign list: got %v", err)
	}
	if _, err := u.UpdateAlertRule(owner, companyID, 3, domain.AlertRulePatch{}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("empty patch: got %v", err)
	}
	patchName := " Обновлённое правило "
	disabled := false
	if got, err := u.UpdateAlertRule(owner, companyID, 3, domain.AlertRulePatch{Name: &patchName, IsActive: &disabled}); err != nil || got.IsActive {
		t.Fatalf("expected disabled rule, got %+v (%v)", got, err)
	}
	if err := u.DeleteAlertRule(manager, companyID, 404); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("manager delete: got %v", err)
	}
	if err := u.DeleteAlertRule(owner, companyID, 404); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing rule delete: got %v", err)
	}
	for _, fields := range []struct{ name, condition string }{
		{" ", "Клиент просит возврат"}, {strings.Repeat("ё", 81), "Клиент просит возврат"},
		{"Возврат", "  абвг  "}, {"Возврат", strings.Repeat("ё", 501)}, {"\x00", "Клиент просит возврат"},
	} {
		rule.Name, rule.Condition = fields.name, fields.condition
		if _, err := u.CreateAlertRule(owner, rule); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("bad rule fields: got %v", err)
		}
	}
}

func TestCustomAlertMatchesApplyIndependentlyOfBuiltinTypes(t *testing.T) {
	const companyID, chatID int64 = 7, 12
	storageFailure := errors.New("custom alert insert failed")
	matches := []domain.CustomAlertMatch{{RuleID: 2, RuleRevision: 1, MessageID: 51}, {RuleID: 3, RuleRevision: 1, MessageID: 51}}
	var builtinCreated bool
	var handled []domain.CustomAlertMatch
	repo := alertRuleRepoStub{
		alertRepoStub: alertRepoStub{
			create: func(_ context.Context, got domain.Alert) (int64, error) {
				if got.Type != domain.AlertTypeComplaint || got.CompanyID != companyID || got.ChatID != chatID {
					t.Fatalf("unexpected built-in alert: %+v", got)
				}
				builtinCreated = true
				return 71, nil
			},
			listByCompany: func(_ context.Context, company int64, filter domain.AlertFilter) ([]domain.Alert, error) {
				if company != companyID || filter.Type == nil || *filter.Type != domain.AlertTypeCustom || filter.RuleID == nil || *filter.RuleID != 3 {
					t.Fatalf("unexpected list request: %d, %+v", company, filter)
				}
				return []domain.Alert{{Type: domain.AlertTypeCustom, ID: 72}}, nil
			},
		},
		createCustom: func(_ context.Context, company, chat int64, match domain.CustomAlertMatch) (int64, error) {
			if company != companyID || chat != chatID {
				t.Fatalf("unexpected custom alert scope: %d, %d", company, chat)
			}
			handled = append(handled, match)
			if match.RuleID == 2 {
				return 0, storageFailure
			}
			return 72, nil
		},
	}
	u := usecase.NewAlertUsecase(repo, testAlertChats(), testAccountsInCompany(companyID))
	err := u.ApplyAIAnalysis(t.Context(), companyID, chatID, &usecase.AIAnalysisResult{
		AlertTypes:    []domain.AlertType{domain.AlertTypeComplaint},
		CustomMatches: append(slices.Clone(matches), matches[1]),
	})
	if !errors.Is(err, storageFailure) || !builtinCreated || !slices.Equal(handled, matches) {
		t.Fatalf("expected one call per rule after built-in processing, got %v (%v), built-in: %t", handled, err, builtinCreated)
	}
	custom, ruleID := domain.AlertTypeCustom, int64(3)
	if alerts, err := u.ListByCompany(t.Context(), companyID, domain.AlertFilter{Type: &custom, RuleID: &ruleID}); err != nil || len(alerts) != 1 {
		t.Fatalf("did not list custom alert: %+v (%v)", alerts, err)
	}
	if _, err := u.Create(t.Context(), domain.Alert{CompanyID: companyID, ChatID: chatID, Type: custom}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("builtin ingestion accepted custom alert: %v", err)
	}
}

type activeRuleSummaryRepo struct {
	*genSummaryRepo
	list func(context.Context, int64) ([]domain.AlertRule, error)
}

func (s activeRuleSummaryRepo) ListActiveAlertRules(ctx context.Context, companyID int64) ([]domain.AlertRule, error) {
	return s.list(ctx, companyID)
}

func TestSummaryCustomAlertsUseScopedRulesAndContextEvidence(t *testing.T) {
	env := newGenEnv()
	owner := domain.WithAuthClaims(t.Context(), domain.AuthClaims{CompanyID: genCompanyID, Role: domain.RoleOwner})
	first := domain.AlertRule{ID: 3, CompanyID: genCompanyID, Revision: 8, IsActive: true}
	second := domain.AlertRule{ID: 4, CompanyID: genCompanyID, Revision: 1, IsActive: true}
	foreign := domain.AlertRule{ID: 5, CompanyID: genOtherCompanyID, Revision: 1, IsActive: true}
	inactive := domain.AlertRule{ID: 6, CompanyID: genCompanyID, Revision: 1}
	repo := activeRuleSummaryRepo{env.summaries, func(ctx context.Context, companyID int64) ([]domain.AlertRule, error) {
		if ctx != owner || companyID != genCompanyID {
			t.Fatalf("unexpected rule scope: %d", companyID)
		}
		return []domain.AlertRule{first, foreign, inactive, second}, nil
	}}
	env.summarizer.fn = func(_ int, in usecase.AnalyzeChatInput) (*usecase.AIAnalysisResult, error) {
		if !slices.Equal(in.CustomRules, []domain.AlertRule{first, second}) {
			t.Fatalf("unexpected rules passed to AI: %+v", in.CustomRules)
		}
		res := genResult()
		res.CustomMatches = []domain.CustomAlertMatch{
			{RuleID: 3, RuleRevision: 900, MessageID: 10}, {RuleID: 3, RuleRevision: 900, MessageID: 12},
			{RuleID: 4, MessageID: 20}, {RuleID: 4, MessageID: 11},
			{RuleID: 5, MessageID: 12}, {RuleID: 6, MessageID: 12}, {RuleID: 999, MessageID: 12},
		}
		return &res, nil
	}
	analysis := &genAnalysisHandler{}
	u := usecase.NewChatSummaryUsecaseWithAI(repo, env.chats, env.accounts, env.messages, env.summarizer, analysis, 50)
	if _, err := u.Generate(owner, genCompanyID, genChatID, true); err != nil {
		t.Fatalf("generation failed: %v", err)
	}
	want := []domain.CustomAlertMatch{{RuleID: 3, RuleRevision: 8, MessageID: 12}, {RuleID: 4, RuleRevision: 1, MessageID: 11}}
	if calls := analysis.snapshot(); len(calls) != 1 || !slices.Equal(calls[0].res.CustomMatches, want) {
		t.Fatalf("unexpected analysis calls: %+v", calls)
	}
}

func TestSummaryKeepsBuiltinAnalysisIfCustomRulesReadFails(t *testing.T) {
	env := newGenEnv()
	repo := activeRuleSummaryRepo{env.summaries, func(context.Context, int64) ([]domain.AlertRule, error) {
		return nil, errors.New("synthetic rule store failure")
	}}
	analysis := &genAnalysisHandler{}
	u := usecase.NewChatSummaryUsecaseWithAI(repo, env.chats, env.accounts, env.messages, env.summarizer, analysis, 50)
	if _, err := u.Generate(t.Context(), genCompanyID, genChatID, true); err != nil {
		t.Fatalf("generation failed: %v", err)
	}
	if calls := analysis.snapshot(); len(calls) != 1 || len(calls[0].res.CustomMatches) != 0 || len(calls[0].res.AlertTypes) != 1 {
		t.Fatalf("unexpected analysis calls: %+v", calls)
	}
}
