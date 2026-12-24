package postgres_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
)

func TestStorageRBACPostgres(t *testing.T) {
	ctx, db := newAuthTestDB(t)
	for _, migration := range []string{
		"000002_create_messages.up.sql",
		"000005_create_alerts.up.sql",
		"000006_create_chat_summaries_and_fks.up.sql",
		"000008_account_constraints_and_assignments.up.sql",
		"000009_unique_active_alerts.up.sql",
		"000014_chat_summary_manual_fields.up.sql",
		"000020_api_tokens.up.sql",
		"000021_custom_alert_rules.up.sql",
		"000023_confirmed_personal_chats.up.sql",
	} {
		content, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", migration))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, string(content)); err != nil {
			t.Fatalf("apply %s: %v", migration, err)
		}
	}
	const fixtures = `
		INSERT INTO companies (id, name) VALUES (1, 'First'), (2, 'Second');
		INSERT INTO employees (id, company_id, name, is_active) VALUES
			(10, 1, 'First manager', true), (11, 1, 'Second manager', true),
			(12, 1, 'Inactive employee', false), (20, 2, 'Other company', true);
		INSERT INTO users (id, company_id, email, password_hash, role, employee_id) VALUES
			(110, 1, 'first@example.test', 'fixture-hash', 'owner', NULL),
			(111, 1, 'manager@example.test', 'fixture-hash', 'manager', 10),
			(120, 2, 'other@example.test', 'fixture-hash', 'owner', NULL);
		INSERT INTO accounts (id, company_id, employee_id, phone) VALUES
			(210, 1, 10, '+1001'), (211, 1, 11, '+1002'), (220, 2, 20, '+2001'),
			(221, 2, 10, '+2002');
		INSERT INTO contacts (id, company_id, telegram_user_id, name) VALUES
			(310, 1, 1010, 'First contact'), (311, 1, 1011, 'Second contact'), (320, 2, 1020, 'Other company');
		INSERT INTO chats (id, account_id, contact_id) VALUES (410, 210, 310), (411, 211, 311), (420, 220, 320);
		INSERT INTO messages (chat_id, telegram_message_id, direction, text) VALUES
			(410, 101, 'in', 'Visible'), (411, 102, 'in', 'Other manager'), (420, 103, 'in', 'Other company');
	`
	if _, err := db.ExecContext(ctx, fixtures); err != nil {
		t.Fatal(err)
	}
	owner := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 1, UserID: 110, Role: domain.RoleOwner})
	employeeID := int64(10)
	manager := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 1, UserID: 111, Role: domain.RoleManager, EmployeeID: &employeeID})
	otherOwner := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 2, UserID: 120, Role: domain.RoleOwner})
	accounts := postgres.NewAccountStorage(db)
	chats := postgres.NewChatStorage(db)
	contacts := postgres.NewContactStorage(db)
	messages := postgres.NewMessageStorage(db)
	alerts := postgres.NewAlertStorage(db)
	summaries := postgres.NewChatSummaryStorage(db)
	audit := postgres.NewAccessLogStorage(db)

	t.Run("accounts and contacts follow company and assignment", func(t *testing.T) {
		list, err := accounts.ListByEmployee(manager, 1, employeeID)
		if err != nil || len(list) != 1 || list[0].ID != 210 {
			t.Fatalf("manager account scope: %v, %v", list, err)
		}
		if list, err := accounts.ListByEmployee(otherOwner, 2, employeeID); err != nil || len(list) != 0 {
			t.Fatalf("inconsistent foreign employee link appeared in account list: %v, %v", list, err)
		}
		if account, err := accounts.GetByID(otherOwner, 221); err != nil || account.EmployeeName != "" {
			t.Fatalf("inconsistent foreign employee link exposed a name: %v", err)
		}
		if _, err := accounts.GetByID(manager, 211); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("same-company unassigned account: %v", err)
		}
		if _, err := accounts.GetByID(owner, 220); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-company account: %v", err)
		}
		if got, err := contacts.ListByCompany(manager, 1); err != nil || len(got) != 1 || got[0].ID != 310 {
			t.Fatalf("manager contact list: %v, %v", got, err)
		}
		if _, err := contacts.GetByID(manager, 311); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("unassigned contact lookup: %v", err)
		}
		if err := accounts.AssignEmployee(owner, 1, 220, 11); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-company account reassignment: %v", err)
		}
		if err := accounts.AssignEmployee(owner, 1, 210, 20); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("reassignment to foreign employee: %v", err)
		}
		if err := accounts.AssignEmployee(owner, 1, 210, 12); !errors.Is(err, domain.ErrValidation) {
			t.Fatalf("reassignment to inactive employee: %v", err)
		}
	})

	t.Run("chat mutations and reads respect assignment", func(t *testing.T) {
		if _, err := chats.GetByID(manager, 411); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("unassigned chat lookup: %v", err)
		}
		if err := chats.UpdateStatus(manager, 1, 411, domain.ChatStatusLost, domain.StatusSourceManual); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("unassigned status mutation: %v", err)
		}
		if err := chats.UpdateAutoStatus(owner, 1, 420, domain.ChatStatusLost); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-company automatic status mutation: %v", err)
		}
		if err := chats.UpdateStatus(manager, 1, 410, domain.ChatStatusInterested, domain.StatusSourceManual); err != nil {
			t.Fatal(err)
		}
		if err := chats.UpdateAutoStatus(manager, 1, 410, domain.ChatStatusLost); err != nil {
			t.Fatal(err)
		}
		if chat, err := chats.GetByID(manager, 410); err != nil || chat.Status != domain.ChatStatusInterested {
			t.Fatalf("automatic update overwrote manual status: %v, %v", chat, err)
		}
		if got, err := messages.ListByChat(manager, 1, 410, 10, 0); err != nil || len(got) != 1 || got[0].Text != "Visible" {
			t.Fatalf("manager message read: %v, %v", got, err)
		}
		if got, err := messages.ListByChat(manager, 1, 411, 10, 0); err != nil || len(got) != 0 {
			t.Fatalf("message list leaked another manager's chat: %v, %v", got, err)
		}
		if got, err := messages.ListLatestByChat(manager, 1, 411, 10); err != nil || len(got) != 0 {
			t.Fatalf("latest messages leaked another manager's chat: %v, %v", got, err)
		}
		if err := summaries.Upsert(manager, 1, domain.ChatSummary{ChatID: 411, Topic: "Disallowed"}); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("unassigned summary mutation: %v", err)
		}
		if err := summaries.Upsert(owner, 1, domain.ChatSummary{ChatID: 411, Topic: "Other manager"}); err != nil {
			t.Fatal(err)
		}
		if _, err := summaries.GetByChatID(manager, 1, 411); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("unassigned summary read: %v", err)
		}
		if err := summaries.Upsert(manager, 1, domain.ChatSummary{ChatID: 410, Topic: "Fresh", LastMessageID: 5}); err != nil {
			t.Fatal(err)
		}
		if err := summaries.Upsert(manager, 1, domain.ChatSummary{ChatID: 410, Topic: "Stale", LastMessageID: 4}); err != nil {
			t.Fatal(err)
		}
		if summary, err := summaries.GetByChatID(manager, 1, 410); err != nil || summary.Topic != "Fresh" {
			t.Fatalf("summary lost monotonicity: %v, %v", summary, err)
		}
	})

	t.Run("alerts and audit records are scoped", func(t *testing.T) {
		alert := domain.Alert{CompanyID: 1, ChatID: 410, Type: domain.AlertTypeComplaint, CreatedAt: time.Now().UTC()}
		ownAlert, err := alerts.Create(manager, alert)
		if err != nil || ownAlert == 0 {
			t.Fatalf("create assigned alert: %d, %v", ownAlert, err)
		}
		alert.ChatID = 420
		if _, err := alerts.Create(owner, alert); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("create cross-company alert: %v", err)
		}
		alert.ChatID = 411
		if _, err := alerts.Create(manager, alert); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("create unassigned alert: %v", err)
		}
		otherAlert, err := alerts.Create(owner, alert)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := alerts.ListActiveByCompany(manager, 1); err != nil || len(got) != 1 || got[0].ID != ownAlert {
			t.Fatalf("manager alerts: %v, %v", got, err)
		}
		if err := alerts.Resolve(manager, 1, otherAlert); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("resolve unassigned alert: %v", err)
		}
		if err := alerts.Resolve(manager, 1, ownAlert); err != nil {
			t.Fatal(err)
		}
		if err := audit.RecordMessageRead(manager, 1, 111, 410); err != nil {
			t.Fatal(err)
		}
		if err := audit.RecordMessageRead(owner, 1, 110, 411); err != nil {
			t.Fatal(err)
		}
		if err := audit.RecordMessageRead(manager, 1, 110, 410); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("forged audit identity: %v", err)
		}
		if err := audit.RecordMessageRead(owner, 1, 110, 420); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("cross-company audit: %v", err)
		}
		if err := accounts.AssignEmployee(owner, 1, 210, 11); err != nil {
			t.Fatal(err)
		}
		if err := audit.RecordMessageRead(manager, 1, 111, 410); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("audit after reassignment: %v", err)
		}
		if err := accounts.AssignEmployee(owner, 1, 210, employeeID); err != nil {
			t.Fatal(err)
		}
		if err := postgres.NewEmployeeStorage(db).Deactivate(owner, 1, employeeID, []domain.AccountTransfer{{AccountID: 210, EmployeeID: 11}}); err != nil {
			t.Fatal(err)
		}
		if err := audit.RecordMessageRead(manager, 1, 111, 410); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("audit after deactivation: %v", err)
		}
		if err := chats.UpdateStatus(manager, 1, 410, domain.ChatStatusLost, domain.StatusSourceManual); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("status mutation after deactivation: %v", err)
		}
		if account, err := accounts.GetByID(owner, 210); err != nil || account.EmployeeID != 11 {
			t.Fatalf("deactivation did not transfer the account: %v, %v", account, err)
		}
		var entries []struct {
			UserID int64 `db:"user_id"`
			ChatID int64 `db:"chat_id"`
		}
		if err := db.SelectContext(ctx, &entries, `SELECT user_id, chat_id FROM access_logs WHERE company_id = 1 AND action = 'read_messages' ORDER BY id`); err != nil {
			t.Fatal(err)
		}
		if len(entries) != 2 || entries[0].UserID != 111 || entries[0].ChatID != 410 || entries[1].UserID != 110 || entries[1].ChatID != 411 {
			t.Fatalf("incorrect audited events: %v", entries)
		}
	})
}
