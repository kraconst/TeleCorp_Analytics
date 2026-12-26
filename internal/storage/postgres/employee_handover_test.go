package postgres_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
	"github.com/kraconst/GO_server/internal/usecase"
)

func TestEmployeeHandoverPostgres(t *testing.T) {
	ctx, db := newAuthTestDB(t)
	for _, migration := range []string{
		"000002_create_messages.up.sql",
		"000004_create_account_daily_stats.up.sql",
		"000008_account_constraints_and_assignments.up.sql",
		"000015_client_reply_wait_boundary.up.sql",
		"000018_account_first_imports.up.sql",
		"000024_response_count.up.sql",
	} {
		content, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", migration))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, string(content)); err != nil {
			t.Fatalf("apply %s: %v", migration, err)
		}
	}
	const fixture = `
		INSERT INTO companies (id, name) VALUES (1, 'First'), (2, 'Other');
		INSERT INTO employees (id, company_id, name, is_active) VALUES
			(10, 1, 'Departing manager', true), (11, 1, 'Owner', true),
			(12, 1, 'Successor', true), (13, 1, 'Inactive', false), (20, 2, 'Other company', true);
		INSERT INTO users (id, company_id, email, password_hash, role, employee_id) VALUES
			(110, 1, 'owner@example.test', 'fixture-hash', 'owner', 11),
			(111, 1, 'manager@example.test', 'fixture-hash', 'manager', 10),
			(112, 1, 'successor@example.test', 'fixture-hash', 'manager', 12);
	`
	if _, err := db.ExecContext(ctx, fixture); err != nil {
		t.Fatal(err)
	}

	departingID, ownerID, successorID := int64(10), int64(11), int64(12)
	owner := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 1, UserID: 110, Role: domain.RoleOwner, EmployeeID: &ownerID})
	departing := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 1, UserID: 111, Role: domain.RoleManager, EmployeeID: &departingID})
	successor := domain.WithAuthClaims(ctx, domain.AuthClaims{CompanyID: 1, UserID: 112, Role: domain.RoleManager, EmployeeID: &successorID})
	accountStore := postgres.NewAccountStorage(db)
	employeeStore := postgres.NewEmployeeStorage(db)
	userStore := postgres.NewUserStorage(db)
	syncStore := postgres.NewTelegramSyncStorage(db)
	session := []byte("synthetic sealed session")
	firstAccount, err := accountStore.Create(owner, domain.Account{
		CompanyID: 1, EmployeeID: departingID, Phone: "+1001", Status: domain.StatusActive,
		TelegramUserID: 101, Session: session,
	})
	if err != nil {
		t.Fatal(err)
	}
	secondAccount, err := accountStore.Create(owner, domain.Account{
		CompanyID: 1, EmployeeID: departingID, Phone: "+1002", Status: domain.StatusConnecting,
	})
	if err != nil {
		t.Fatal(err)
	}
	dialog := usecase.TelegramDialog{TelegramUserID: 301, Name: "Fixture contact"}
	firstMessage := domain.Message{
		TelegramMessageID: 1, Direction: domain.MessageDirectionIn,
		SentAt: time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC),
	}
	original, err := syncStore.ImportDialog(ctx, 1, firstAccount, dialog, []domain.Message{firstMessage})
	if err != nil || original.ChatID == 0 || original.NewMessages != 1 {
		t.Fatalf("initial import: %+v, %v", original, err)
	}
	const metricsQuery = `SELECT day, messages_in, messages_out, active_chats, new_contacts, avg_response_time
		FROM account_daily_stats WHERE account_id = $1 ORDER BY day`
	var originalStats []domain.AccountDailyStats
	if err := db.SelectContext(ctx, &originalStats, metricsQuery, firstAccount); err != nil || len(originalStats) != 1 {
		t.Fatalf("read initial metrics: %+v, %v", originalStats, err)
	}

	assertOwner := func(t *testing.T, accountID, employeeID int64) {
		t.Helper()
		account, err := accountStore.GetByID(owner, accountID)
		if err != nil || account.EmployeeID != employeeID {
			t.Fatalf("account %d assignment = %+v, %v, want employee %d", accountID, account, err, employeeID)
		}
	}
	plan := []domain.AccountTransfer{{AccountID: firstAccount, EmployeeID: ownerID}, {AccountID: secondAccount, EmployeeID: successorID}}
	t.Run("invalid plans leave everything unchanged", func(t *testing.T) {
		if err := employeeStore.Deactivate(departing, 1, departingID, plan); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("manager could request handover: %v", err)
		}
		if err := employeeStore.Deactivate(owner, 2, departingID, plan); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("handover in another company: %v", err)
		}
		if err := employeeStore.Deactivate(owner, 1, ownerID, nil); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("owner employee deactivation: %v", err)
		}
		for _, test := range []struct {
			name      string
			transfers []domain.AccountTransfer
			want      error
		}{
			{"missing account", plan[:1], domain.ErrConflict},
			{"stale account", []domain.AccountTransfer{plan[0], {AccountID: 999, EmployeeID: successorID}}, domain.ErrConflict},
			{"inactive destination", []domain.AccountTransfer{plan[0], {AccountID: secondAccount, EmployeeID: 13}}, domain.ErrValidation},
			{"foreign destination", []domain.AccountTransfer{plan[0], {AccountID: secondAccount, EmployeeID: 20}}, domain.ErrNotFound},
		} {
			t.Run(test.name, func(t *testing.T) {
				if err := employeeStore.Deactivate(owner, 1, departingID, test.transfers); !errors.Is(err, test.want) {
					t.Fatalf("deactivation error = %v, want %v", err, test.want)
				}
				employee, err := employeeStore.GetByID(owner, departingID)
				if err != nil || !employee.IsActive {
					t.Fatalf("departing employee after rejected plan: %+v, %v", employee, err)
				}
				assertOwner(t, firstAccount, departingID)
				assertOwner(t, secondAccount, departingID)
			})
		}
	})

	t.Run("failure during the second transfer rolls back the first", func(t *testing.T) {
		if _, err := db.ExecContext(ctx, `ALTER TABLE accounts ADD CONSTRAINT test_reject_handover
			CHECK (phone <> '+1002' OR employee_id <> 12)`); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := db.ExecContext(ctx, `ALTER TABLE accounts DROP CONSTRAINT test_reject_handover`); err != nil {
				t.Error(err)
			}
		})
		if err := employeeStore.Deactivate(owner, 1, departingID, plan); err == nil {
			t.Fatal("handover succeeded despite the second account write failing")
		}
		assertOwner(t, firstAccount, departingID)
		assertOwner(t, secondAccount, departingID)
		employee, err := employeeStore.GetByID(owner, departingID)
		if err != nil || !employee.IsActive {
			t.Fatalf("employee changed despite rollback: %+v, %v", employee, err)
		}
		var historyCount int
		if err := db.GetContext(ctx, &historyCount, `SELECT COUNT(*) FROM account_assignments WHERE account_id IN ($1, $2)`, firstAccount, secondAccount); err != nil || historyCount != 2 {
			t.Fatalf("assignment history changed despite rollback: %d, %v", historyCount, err)
		}
	})

	type requestResult struct {
		destination int64
		err         error
	}
	requests := make(chan requestResult, 2)
	alternate := []domain.AccountTransfer{plan[0], {AccountID: secondAccount, EmployeeID: ownerID}}
	for _, candidate := range [][]domain.AccountTransfer{plan, alternate} {
		go func() {
			requests <- requestResult{candidate[1].EmployeeID, employeeStore.Deactivate(owner, 1, departingID, candidate)}
		}()
	}
	var winnerID int64
	var conflicts int
	for range 2 {
		result := <-requests
		switch {
		case result.err == nil:
			winnerID = result.destination
		case errors.Is(result.err, domain.ErrConflict):
			conflicts++
		default:
			t.Fatalf("deactivate with handover: %v", result.err)
		}
	}
	if winnerID == 0 || conflicts != 1 {
		t.Fatalf("expected one successful plan and one conflict, got winner %d and %d conflicts", winnerID, conflicts)
	}
	assertOwner(t, firstAccount, ownerID)
	assertOwner(t, secondAccount, winnerID)
	if err := employeeStore.Deactivate(owner, 1, departingID, nil); err != nil {
		t.Fatalf("repeated deactivation without transfers: %v", err)
	}
	if active, err := userStore.HasActiveManager(ctx, 1, 111, departingID); err != nil || active {
		t.Fatalf("departing manager still has access: %t, %v", active, err)
	}
	if _, err := accountStore.GetByID(departing, firstAccount); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("old manager can see transferred account: %v", err)
	}
	if winnerID == successorID {
		if account, err := accountStore.GetByID(successor, secondAccount); err != nil || account.Status != domain.StatusConnecting {
			t.Fatalf("direct transfer changed account status or access: %+v, %v", account, err)
		}
	}
	if _, err := accountStore.GetByID(successor, firstAccount); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("successor can see the owner's temporary account: %v", err)
	}
	if stored, err := accountStore.LoadSession(ctx, 1, firstAccount); err != nil || !bytes.Equal(stored, session) {
		t.Fatalf("transfer changed stored session, error: %v", err)
	}
	var transferredStats []domain.AccountDailyStats
	if err := db.SelectContext(ctx, &transferredStats, metricsQuery, firstAccount); err != nil || !reflect.DeepEqual(transferredStats, originalStats) {
		t.Fatalf("transfer changed daily metrics: %+v, %v", transferredStats, err)
	}
	nextMessage := firstMessage
	nextMessage.TelegramMessageID = 2
	nextMessage.SentAt = firstMessage.SentAt.Add(time.Minute)
	continued, err := syncStore.ImportDialog(ctx, 1, firstAccount, dialog, []domain.Message{firstMessage, nextMessage})
	if err != nil || continued.ChatID != original.ChatID || continued.NewMessages != 1 {
		t.Fatalf("import while temporarily assigned to owner: %+v, %v", continued, err)
	}
	if err := accountStore.AssignEmployee(owner, 1, firstAccount, successorID); err != nil {
		t.Fatal(err)
	}
	if account, err := accountStore.GetByID(successor, firstAccount); err != nil || account.Status != domain.StatusActive || account.TelegramUserID != 101 {
		t.Fatalf("successor can no longer use original Telegram account: %+v, %v", account, err)
	}
	var periods []struct {
		EmployeeID int64      `db:"employee_id"`
		FromTime   time.Time  `db:"from_time"`
		ToTime     *time.Time `db:"to_time"`
	}
	if err := db.SelectContext(ctx, &periods, `SELECT employee_id, from_time, to_time
		FROM account_assignments WHERE account_id = $1 ORDER BY from_time`, firstAccount); err != nil {
		t.Fatal(err)
	}
	if len(periods) != 3 || periods[0].EmployeeID != departingID || periods[1].EmployeeID != ownerID ||
		periods[2].EmployeeID != successorID || periods[0].ToTime == nil || periods[1].ToTime == nil ||
		!periods[0].ToTime.Equal(periods[1].FromTime) || !periods[1].ToTime.Equal(periods[2].FromTime) || periods[2].ToTime != nil {
		t.Fatalf("assignment history is discontinuous or duplicated: %+v", periods)
	}
}
