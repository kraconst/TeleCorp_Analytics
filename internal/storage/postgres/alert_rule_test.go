package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
)

func TestCustomAlertStoragePostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	repo := postgres.NewAlertStorage(db)
	summaries := postgres.NewChatSummaryStorage(db)
	owner := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 1, Role: domain.RoleOwner})
	foreignOwner := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 2, Role: domain.RoleOwner})
	managerID := int64(1)
	manager := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 1, Role: domain.RoleManager, EmployeeID: &managerID})
	const fixtures = `
		INSERT INTO messages (id, chat_id, telegram_message_id, direction, sent_at) VALUES
		(401, 301, 1, 'in', NOW() - INTERVAL '2 minutes'),
		(402, 301, 2, 'in', NOW() - INTERVAL '1 minute'),
		(403, 302, 1, 'in', NOW()),
		(404, 303, 1, 'in', NOW())
	`
	if _, err := db.ExecContext(ctx, fixtures); err != nil {
		t.Fatal(err)
	}
	requireError := func(err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("got error %v, want %v", err, want)
		}
	}
	create := func(ctx context.Context, companyID int64, name string) *domain.AlertRule {
		t.Helper()
		rule, err := repo.CreateAlertRule(ctx, domain.AlertRule{
			CompanyID: companyID, Name: name, Condition: "Client requested a return", IsActive: true,
		})
		if err != nil || rule == nil || rule.Revision != 1 || !rule.IsActive || rule.CreatedAt.IsZero() {
			t.Fatalf("create active rule: %+v, %v", rule, err)
		}
		return rule
	}
	first := create(owner, 1, "Refund")
	second := create(owner, 1, "Delivery")
	foreign := create(foreignOwner, 2, "Refund")
	_, err := repo.CreateAlertRule(owner, domain.AlertRule{CompanyID: 1, Name: "REFUND", Condition: first.Condition})
	requireError(err, domain.ErrConflict)
	_, err = repo.ListAlertRules(manager, 1)
	requireError(err, domain.ErrForbidden)
	_, err = repo.UpdateAlertRule(manager, 1, first.ID, domain.AlertRulePatch{})
	requireError(err, domain.ErrForbidden)
	_, err = repo.ListAlertRules(owner, 2)
	requireError(err, domain.ErrForbidden)
	_, err = summaries.ListActiveAlertRules(manager, 2)
	requireError(err, domain.ErrForbidden)
	requireError(repo.DeleteAlertRule(owner, 1, foreign.ID), domain.ErrNotFound)
	ordered, err := repo.ListAlertRules(owner, 1)
	if err != nil || len(ordered) != 2 || ordered[0].ID != second.ID || ordered[1].ID != first.ID {
		t.Fatalf("list company rules: %+v, %v", ordered, err)
	}
	activeRules, err := summaries.ListActiveAlertRules(manager, 1)
	if err != nil || len(activeRules) != 2 || activeRules[0].ID != first.ID || activeRules[1].ID != second.ID {
		t.Fatalf("list active rules for manager summary: %+v, %v", activeRules, err)
	}

	match := func(rule *domain.AlertRule, messageID int64) domain.CustomAlertMatch {
		return domain.CustomAlertMatch{RuleID: rule.ID, RuleRevision: rule.Revision, MessageID: messageID}
	}
	insert := func(rule *domain.AlertRule, messageID int64) int64 {
		t.Helper()
		id, err := repo.CreateCustomAlert(manager, 1, 301, match(rule, messageID))
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	if id := insert(foreign, 401); id != 0 {
		t.Fatalf("foreign rule inserted alert %d", id)
	}
	if id := insert(first, 403); id != 0 {
		t.Fatalf("foreign chat evidence inserted alert %d", id)
	}
	_, err = repo.CreateCustomAlert(manager, 1, 302, match(first, 403))
	requireError(err, domain.ErrForbidden)
	_, err = repo.CreateCustomAlert(owner, 1, 303, match(first, 404))
	requireError(err, domain.ErrNotFound)
	firstID := insert(first, 401)
	if firstID == 0 || insert(first, 401) != 0 || insert(first, 402) != 0 {
		t.Fatal("active alert was missing or repeated")
	}
	secondID := insert(second, 401)
	if secondID == 0 || secondID == firstID {
		t.Fatal("independent rules could not coexist")
	}
	active, err := repo.ListActiveByCompany(manager, 1)
	if err != nil || len(active) != 2 || active[0].RuleName != second.Name || active[1].RuleName != first.Name {
		t.Fatalf("manager active alerts: %+v, %v", active, err)
	}
	requireError(repo.Resolve(manager, 1, firstID), nil)
	if insert(first, 401) != 0 || insert(first, 402) != 0 {
		t.Fatal("an event before the last resolution reopened the alert")
	}

	disabled := false
	renamed := "Updated refund"
	updatedCondition := "Customer wants a refund"
	disabledRule, err := repo.UpdateAlertRule(owner, 1, first.ID, domain.AlertRulePatch{Name: &renamed, Condition: &updatedCondition, IsActive: &disabled})
	if err != nil || disabledRule.Revision != first.Revision+1 || disabledRule.IsActive {
		t.Fatalf("disable rule: %+v, %v", disabledRule, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO messages (id, chat_id, telegram_message_id, direction, sent_at)
		VALUES (405, 301, 3, 'in', NOW() + INTERVAL '1 second')`); err != nil {
		t.Fatal(err)
	}
	if insert(disabledRule, 405) != 0 || insert(first, 405) != 0 {
		t.Fatal("inactive or stale rule generated an alert")
	}
	activeRules, err = summaries.ListActiveAlertRules(manager, 1)
	if err != nil || len(activeRules) != 1 || activeRules[0].ID != second.ID {
		t.Fatalf("inactive rule remained available: %+v, %v", activeRules, err)
	}
	enabled := true
	reenabled, err := repo.UpdateAlertRule(owner, 1, first.ID, domain.AlertRulePatch{IsActive: &enabled})
	if err != nil || !reenabled.IsActive || reenabled.Revision != disabledRule.Revision+1 {
		t.Fatalf("enable rule: %+v, %v", reenabled, err)
	}
	if insert(first, 405) != 0 {
		t.Fatal("re-enabled rule applied a stale revision")
	}
	newID := insert(reenabled, 405)
	if newID == 0 || newID == firstID {
		t.Fatal("a new event did not recreate the alert")
	}
	filtered, err := repo.ListByCompany(manager, 1, domain.AlertFilter{RuleID: &first.ID, Resolved: domain.AlertResolvedAll})
	if err != nil || len(filtered) != 2 {
		t.Fatalf("filter by rule ID: %+v, %v", filtered, err)
	}
	requireError(repo.DeleteAlertRule(owner, 1, first.ID), nil)
	if insert(reenabled, 405) != 0 {
		t.Fatal("deleted rule generated an alert")
	}
	archive, err := repo.ListByCompany(manager, 1, domain.AlertFilter{Resolved: domain.AlertResolvedTrue})
	if err != nil || len(archive) != 1 || archive[0].ID != firstID || archive[0].RuleID != nil ||
		archive[0].RuleName != first.Name || archive[0].RuleCondition != first.Condition {
		t.Fatalf("archive snapshot: %+v, %v", archive, err)
	}
	active, err = repo.ListActiveByCompany(manager, 1)
	if err != nil || len(active) != 2 || active[0].ID != newID || active[0].RuleID != nil ||
		active[0].RuleName != renamed || active[0].RuleCondition != updatedCondition {
		t.Fatalf("active snapshot: %+v, %v", active, err)
	}
}

func TestAlertRuleConcurrentLimitPostgres(t *testing.T) {
	ctx, db := newTelegramSyncTestDB(t)
	repo := postgres.NewAlertStorage(db)
	const companyID = 1
	if _, err := db.ExecContext(ctx, `
		INSERT INTO alert_rules(company_id, name, condition)
		SELECT $1, 'Rule ' || value, 'Always evaluate safety'
		FROM generate_series(1,$2) AS value
	`, companyID, domain.MaxActiveAlertRules-1); err != nil {
		t.Fatal(err)
	}
	inactive, err := repo.CreateAlertRule(ctx, domain.AlertRule{CompanyID: companyID, Name: "Paused", Condition: "Check for duplicate alerts"})
	if err != nil || inactive.IsActive {
		t.Fatalf("create inactive: %+v, %v", inactive, err)
	}
	start := make(chan struct{})
	errs := make(chan error, 2)
	go func() {
		<-start
		_, err := repo.CreateAlertRule(ctx, domain.AlertRule{CompanyID: companyID, Name: "Another", Condition: "Check for duplicate alerts", IsActive: true})
		errs <- err
	}()
	go func() {
		<-start
		enabled := true
		_, err := repo.UpdateAlertRule(ctx, companyID, inactive.ID, domain.AlertRulePatch{IsActive: &enabled})
		errs <- err
	}()
	close(start)
	first, second := <-errs, <-errs
	if !((first == nil && errors.Is(second, domain.ErrValidation)) || (second == nil && errors.Is(first, domain.ErrValidation))) {
		t.Fatalf("concurrent writer outcomes: %v and %v", first, second)
	}
	rules, err := postgres.NewChatSummaryStorage(db).ListActiveAlertRules(ctx, companyID)
	if err != nil || len(rules) != domain.MaxActiveAlertRules {
		t.Fatalf("active rules: %d, %v", len(rules), err)
	}
	_, err = repo.CreateAlertRule(ctx, domain.AlertRule{CompanyID: companyID, Name: "RULE 1", Condition: "Check for duplicates", IsActive: true})
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("duplicate at limit got %v", err)
	}
}

func TestCustomAlertMigrationDownUpPostgres(t *testing.T) {
	ctx, db := newTagTestDB(t)
	repo := postgres.NewAlertStorage(db)
	builtinID, err := repo.Create(ctx, domain.Alert{CompanyID: 1, ChatID: 301, Type: domain.AlertTypeComplaint})
	if err != nil || builtinID == 0 {
		t.Fatalf("create builtin: %d, %v", builtinID, err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO alerts (company_id, chat_id, type, rule_name_snapshot, rule_condition_snapshot, custom_event_message_id)
		VALUES (1, 301, 'custom', 'Paused rule', 'Synthetic condition', 99)
	`); err != nil {
		t.Fatal(err)
	}
	applyPersonalChatMigration(t, ctx, db, "down")
	applyCustomAlertMigration(t, ctx, db, "down")
	var count int
	if err := db.GetContext(ctx, &count, `SELECT count(*) FROM alerts WHERE id = $1 AND type = 'complaint'`, builtinID); err != nil || count != 1 {
		t.Fatalf("down removed existing builtin alert: %d, %v", count, err)
	}
	const duplicateBuiltin = `INSERT INTO alerts (company_id, chat_id, type)
		VALUES (1, 301, 'complaint') ON CONFLICT (chat_id, type) WHERE resolved_at IS NULL DO NOTHING`
	if res, err := db.ExecContext(ctx, duplicateBuiltin); err != nil {
		t.Fatal(err)
	} else if n, err := res.RowsAffected(); err != nil || n != 0 {
		t.Fatalf("down failed to restore builtin deduplication: %d, %v", n, err)
	}
	applyCustomAlertMigration(t, ctx, db, "up")
	applyPersonalChatMigration(t, ctx, db, "up")
	alerts, err := repo.ListActiveByCompany(ctx, 1)
	if err != nil || len(alerts) != 1 || alerts[0].ID != builtinID || alerts[0].RuleID != nil {
		t.Fatalf("up did not preserve builtin: %+v, %v", alerts, err)
	}
}

func applyCustomAlertMigration(t *testing.T, ctx context.Context, db *sqlx.DB, direction string) {
	t.Helper()
	path := filepath.Join("..", "..", "..", "migrations", fmt.Sprintf("000017_custom_alert_rules.%s.sql", direction))
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, string(raw)); err != nil {
		t.Fatalf("apply custom alert migration %s: %v", direction, err)
	}
}
