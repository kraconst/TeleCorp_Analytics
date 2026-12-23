package postgres_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
)

const (
	searchOwnerUser      = int64(701)
	searchAnnaUser       = int64(702)
	searchBorisUser      = int64(703)
	searchOtherOwnerUser = int64(704)
	searchChatA2         = int64(504)
)

type searchLogRow struct {
	CompanyID int64  `db:"company_id"`
	UserID    int64  `db:"user_id"`
	ChatID    int64  `db:"chat_id"`
	Action    string `db:"action"`
}

func searchUserClaims(ctx context.Context, companyID, userID int64, role domain.UserRole, employeeID int64) context.Context {
	claims := domain.AuthClaims{CompanyID: companyID, UserID: userID, Role: role}
	if employeeID > 0 {
		claims.EmployeeID = &employeeID
	}
	return domain.WithAuthClaims(ctx, claims)
}

// TestRecordMessageSearchRejectsWithoutQuery uses a storage without a DB handle,
// so any issued query would panic.
func TestRecordMessageSearchRejectsWithoutQuery(t *testing.T) {
	logs := postgres.NewAccessLogStorage(nil)
	ctx := searchUserClaims(context.Background(), 1, 2, domain.RoleOwner, 0)
	for _, tc := range []struct {
		name              string
		companyID, userID int64
		chatIDs           []int64
		want              error
	}{
		{"zero company", 0, 2, []int64{3}, domain.ErrValidation},
		{"negative user", 1, -2, []int64{3}, domain.ErrValidation},
		{"zero chat", 1, 2, []int64{3, 0}, domain.ErrValidation},
		{"negative chat", 1, 2, []int64{-3, 3}, domain.ErrValidation},
		{"invalid company with empty list", 0, 2, nil, domain.ErrValidation},
		{"other user in claims", 1, 9, []int64{3}, domain.ErrForbidden},
		{"other company in claims", 9, 2, []int64{3}, domain.ErrForbidden},
		{"nil list", 1, 2, nil, nil},
		{"empty list", 1, 2, []int64{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := logs.RecordMessageSearch(ctx, tc.companyID, tc.userID, tc.chatIDs); !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestRecordMessageSearchPostgres(t *testing.T) {
	f := newSearchTestDB(t)
	const fixtures = `
		INSERT INTO users (id, company_id, email, password_hash, role, employee_id) VALUES
			(701, 101, 'search-owner@example.test', 'fixture-hash', 'owner', NULL),
			(702, 101, 'search-anna@example.test', 'fixture-hash', 'manager', 201),
			(703, 101, 'search-boris@example.test', 'fixture-hash', 'manager', 202),
			(704, 102, 'search-other@example.test', 'fixture-hash', 'owner', NULL);
		INSERT INTO chats (id, account_id, contact_id) VALUES (504, 301, 402);
	`
	if _, err := f.db.ExecContext(f.ctx, fixtures); err != nil {
		t.Fatalf("seed access log fixtures: %v", err)
	}
	logs := postgres.NewAccessLogStorage(f.db)
	owner := searchUserClaims(f.ctx, searchCompanyA, searchOwnerUser, domain.RoleOwner, 0)
	anna := searchUserClaims(f.ctx, searchCompanyA, searchAnnaUser, domain.RoleManager, searchAnna)
	boris := searchUserClaims(f.ctx, searchCompanyA, searchBorisUser, domain.RoleManager, searchBoris)

	// takeRows returns everything logged since the previous call.
	takeRows := func(t *testing.T) []searchLogRow {
		t.Helper()
		rows := make([]searchLogRow, 0)
		if err := f.db.SelectContext(f.ctx, &rows, `SELECT company_id, user_id, chat_id, action FROM access_logs ORDER BY id`); err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.ExecContext(f.ctx, `DELETE FROM access_logs`); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	assertLogged := func(t *testing.T, err error, userID int64, chatIDs ...int64) {
		t.Helper()
		if err != nil {
			t.Fatalf("record search: %v", err)
		}
		want := make([]searchLogRow, 0, len(chatIDs))
		for _, chatID := range chatIDs {
			want = append(want, searchLogRow{CompanyID: searchCompanyA, UserID: userID, ChatID: chatID, Action: "search_messages"})
		}
		if got := takeRows(t); !reflect.DeepEqual(got, want) {
			t.Fatalf("access log = %+v, want %+v", got, want)
		}
	}
	assertRejected := func(t *testing.T, err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("error = %v, want %v", err, want)
		}
		if got := takeRows(t); len(got) != 0 {
			t.Fatalf("rejected search left access log rows: %+v", got)
		}
	}
	exec := func(t *testing.T, query string) {
		t.Helper()
		if _, err := f.db.ExecContext(f.ctx, query); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("owner logs every distinct chat once", func(t *testing.T) {
		chatIDs := []int64{searchChatB, searchChatA2, searchChatA, searchChatB, searchChatA}
		original := append([]int64(nil), chatIDs...)
		err := logs.RecordMessageSearch(owner, searchCompanyA, searchOwnerUser, chatIDs)
		assertLogged(t, err, searchOwnerUser, searchChatA, searchChatB, searchChatA2)
		if !reflect.DeepEqual(chatIDs, original) {
			t.Fatalf("input slice was modified: %v", chatIDs)
		}
	})

	t.Run("manager logs own chats", func(t *testing.T) {
		err := logs.RecordMessageSearch(anna, searchCompanyA, searchAnnaUser, []int64{searchChatA2, searchChatA, searchChatA2})
		assertLogged(t, err, searchAnnaUser, searchChatA, searchChatA2)
	})

	t.Run("empty list writes nothing", func(t *testing.T) {
		assertLogged(t, logs.RecordMessageSearch(owner, searchCompanyA, searchOwnerUser, nil), searchOwnerUser)
	})

	t.Run("one inaccessible chat rejects the whole list", func(t *testing.T) {
		assertRejected(t, logs.RecordMessageSearch(owner, searchCompanyA, searchOwnerUser, []int64{searchChatA, searchChatC}), domain.ErrNotFound)
		assertRejected(t, logs.RecordMessageSearch(owner, searchCompanyA, searchOwnerUser, []int64{searchChatA, searchMissingID}), domain.ErrNotFound)
		assertRejected(t, logs.RecordMessageSearch(anna, searchCompanyA, searchAnnaUser, []int64{searchChatA, searchChatC}), domain.ErrNotFound)
		assertRejected(t, logs.RecordMessageSearch(anna, searchCompanyA, searchAnnaUser, []int64{searchChatA, searchChatB}), domain.ErrForbidden)
	})

	t.Run("claims must match the user", func(t *testing.T) {
		chatIDs := []int64{searchChatA}
		assertRejected(t, logs.RecordMessageSearch(anna, searchCompanyA, searchOwnerUser, chatIDs), domain.ErrForbidden)
		assertRejected(t, logs.RecordMessageSearch(owner, searchCompanyB, searchOwnerUser, chatIDs), domain.ErrForbidden)
		forgedRole := searchUserClaims(f.ctx, searchCompanyA, searchAnnaUser, domain.RoleOwner, 0)
		assertRejected(t, logs.RecordMessageSearch(forgedRole, searchCompanyA, searchAnnaUser, chatIDs), domain.ErrForbidden)
		forgedEmployee := searchUserClaims(f.ctx, searchCompanyA, searchAnnaUser, domain.RoleManager, searchBoris)
		assertRejected(t, logs.RecordMessageSearch(forgedEmployee, searchCompanyA, searchAnnaUser, []int64{searchChatB}), domain.ErrForbidden)
		foreignUser := searchUserClaims(f.ctx, searchCompanyA, searchOtherOwnerUser, domain.RoleOwner, 0)
		assertRejected(t, logs.RecordMessageSearch(foreignUser, searchCompanyA, searchOtherOwnerUser, chatIDs), domain.ErrNotFound)
	})

	t.Run("without claims the stored role still limits a manager", func(t *testing.T) {
		assertLogged(t, logs.RecordMessageSearch(f.ctx, searchCompanyA, searchAnnaUser, []int64{searchChatA}), searchAnnaUser, searchChatA)
		assertRejected(t, logs.RecordMessageSearch(f.ctx, searchCompanyA, searchAnnaUser, []int64{searchChatB}), domain.ErrForbidden)
	})

	t.Run("failed insert rolls back every row", func(t *testing.T) {
		exec(t, `ALTER TABLE access_logs ADD CONSTRAINT chk_test_reject_chat CHECK (chat_id <> 504)`)
		err := logs.RecordMessageSearch(owner, searchCompanyA, searchOwnerUser, []int64{searchChatA, searchChatA2})
		exec(t, `ALTER TABLE access_logs DROP CONSTRAINT chk_test_reject_chat`)
		if err == nil {
			t.Fatal("expected the rejected insert to return an error")
		}
		if got := takeRows(t); len(got) != 0 {
			t.Fatalf("failed insert left access log rows: %+v", got)
		}
	})

	t.Run("inactive manager is rejected", func(t *testing.T) {
		exec(t, `UPDATE employees SET is_active = false WHERE id = 201`)
		err := logs.RecordMessageSearch(anna, searchCompanyA, searchAnnaUser, []int64{searchChatA})
		exec(t, `UPDATE employees SET is_active = true WHERE id = 201`)
		assertRejected(t, err, domain.ErrForbidden)
	})

	t.Run("account transfer applies immediately", func(t *testing.T) {
		if err := postgres.NewAccountStorage(f.db).AssignEmployee(owner, searchCompanyA, searchAccountA, searchBoris); err != nil {
			t.Fatal(err)
		}
		chatIDs := []int64{searchChatA, searchChatA2}
		assertRejected(t, logs.RecordMessageSearch(anna, searchCompanyA, searchAnnaUser, chatIDs), domain.ErrForbidden)
		assertLogged(t, logs.RecordMessageSearch(boris, searchCompanyA, searchBorisUser, append(chatIDs, searchChatB)), searchBorisUser, searchChatA, searchChatB, searchChatA2)
	})
}
