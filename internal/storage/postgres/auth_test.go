package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
	"github.com/kraconst/GO_server/internal/usecase"
)

func TestAuthStorageRegistrationAndInvitationPostgres(t *testing.T) {
	ctx, db := newAuthTestDB(t)
	var repo usecase.AuthRepository = postgres.NewUserStorage(db)
	employees := postgres.NewEmployeeStorage(db)
	company := domain.Company{Name: "Example company", Timezone: "Europe/Moscow", NoReplyThreshold: domain.DefaultNoReplyThreshold}
	employee := domain.Employee{Name: "Example owner", Position: "Owner", IsActive: true}
	owner := domain.User{Email: " Owner@Example.test ", PasswordHash: "fixture-hash"}

	registeredCompany, registeredOwner, err := repo.Register(ctx, company, employee, owner)
	if err != nil {
		t.Fatalf("register company: %v", err)
	}
	if registeredCompany.ID == 0 || registeredCompany.Name != company.Name || registeredCompany.Timezone != company.Timezone ||
		registeredCompany.NoReplyThreshold != company.NoReplyThreshold || registeredCompany.CreatedAt.IsZero() ||
		registeredCompany.MaxTagsPerCompany != domain.DefaultMaxTagsPerCompany || registeredCompany.MaxTagsPerChat != domain.DefaultMaxTagsPerChat {
		t.Fatalf("unexpected registered company: %+v", registeredCompany)
	}
	if registeredOwner.ID == 0 || registeredOwner.CompanyID != registeredCompany.ID || registeredOwner.Email != "owner@example.test" ||
		registeredOwner.Role != domain.RoleOwner || registeredOwner.EmployeeID == nil || registeredOwner.CreatedAt.IsZero() || registeredOwner.PasswordHash != "" {
		t.Fatal("registration returned incorrect owner metadata")
	}
	ownerEmployee, err := employees.GetByID(ctx, *registeredOwner.EmployeeID)
	if err != nil || ownerEmployee.CompanyID != registeredCompany.ID || ownerEmployee.Name != employee.Name ||
		ownerEmployee.Position != employee.Position || !ownerEmployee.IsActive {
		t.Fatalf("incorrect owner employee: %v", err)
	}

	// Preserve case-insensitive login for a legacy mixed-case row. The next
	// registration's normalized address differs from the value in that row.
	if _, err := db.ExecContext(ctx, `UPDATE users SET email = $1 WHERE id = $2`, "Owner@Example.test", registeredOwner.ID); err != nil {
		t.Fatal("could not seed legacy email casing")
	}
	byEmail, err := repo.GetByEmail(ctx, " OWNER@example.TEST ")
	if err != nil || byEmail.ID != registeredOwner.ID || byEmail.PasswordHash != owner.PasswordHash {
		t.Fatalf("case-insensitive lookup failed: %v", err)
	}
	if _, _, err := repo.Register(ctx, company, employee, owner); !errors.Is(err, domain.ErrConflict) ||
		strings.Contains(err.Error(), "example.test") || strings.Contains(err.Error(), owner.PasswordHash) {
		t.Fatal("duplicate registration must report a generic conflict")
	}
	var counts struct {
		Companies int `db:"company_count"`
		Employees int `db:"employee_count"`
		Users     int `db:"user_count"`
	}
	if err := db.GetContext(ctx, &counts, `SELECT (SELECT COUNT(*) FROM companies) AS company_count,
		(SELECT COUNT(*) FROM employees) AS employee_count, (SELECT COUNT(*) FROM users) AS user_count`); err != nil {
		t.Fatal(err)
	}
	if counts.Companies != 1 || counts.Employees != 1 || counts.Users != 1 {
		t.Fatalf("duplicate registration was not rolled back: %+v", counts)
	}

	otherCompany, otherOwner, err := repo.Register(ctx, company, employee, domain.User{Email: "other@example.test", PasswordHash: owner.PasswordHash})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetByCompanyAndID(ctx, otherCompany.ID, registeredOwner.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-company user lookup: %v", err)
	}
	byID, err := repo.GetByCompanyAndID(ctx, registeredCompany.ID, registeredOwner.ID)
	if err != nil || byID.ID != registeredOwner.ID || byID.PasswordHash != "" {
		t.Fatalf("scoped user lookup failed: %v", err)
	}
	manager := domain.User{CompanyID: registeredCompany.ID, EmployeeID: otherOwner.EmployeeID, Email: "Manager@Example.test", PasswordHash: owner.PasswordHash}
	if _, err := repo.InviteManager(ctx, manager); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-company invitation: %v", err)
	}
	inactiveEmployeeID, err := employees.Create(ctx, domain.Employee{CompanyID: registeredCompany.ID, Name: "Inactive employee", IsActive: true})
	if err != nil {
		t.Fatal(err)
	}
	manager.EmployeeID = &inactiveEmployeeID
	if err := employees.Deactivate(ctx, registeredCompany.ID, inactiveEmployeeID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.InviteManager(ctx, manager); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("inactive employee invitation: %v", err)
	}
	managerEmployeeID, err := employees.Create(ctx, domain.Employee{CompanyID: registeredCompany.ID, Name: "Example manager", IsActive: true})
	if err != nil {
		t.Fatal(err)
	}
	manager.EmployeeID = &managerEmployeeID
	invited, err := repo.InviteManager(ctx, manager)
	if err != nil || invited.ID == 0 || invited.CompanyID != registeredCompany.ID || invited.Role != domain.RoleManager ||
		invited.EmployeeID == nil || *invited.EmployeeID != managerEmployeeID || invited.Email != "manager@example.test" || invited.PasswordHash != "" {
		t.Fatalf("active employee invitation failed: %v", err)
	}
	if active, err := repo.HasActiveManager(ctx, registeredCompany.ID, invited.ID, managerEmployeeID); err != nil || !active {
		t.Fatalf("active manager lookup: %v, %v", active, err)
	}
	if active, err := repo.HasActiveManager(ctx, otherCompany.ID, invited.ID, managerEmployeeID); err != nil || active {
		t.Fatalf("cross-company manager lookup: %v, %v", active, err)
	}
	if active, err := repo.HasActiveManager(ctx, registeredCompany.ID, invited.ID, *otherOwner.EmployeeID); err != nil || active {
		t.Fatalf("wrong employee manager lookup: %v, %v", active, err)
	}
	if err := employees.Deactivate(ctx, registeredCompany.ID, managerEmployeeID, nil); err != nil {
		t.Fatal(err)
	}
	if active, err := repo.HasActiveManager(ctx, registeredCompany.ID, invited.ID, managerEmployeeID); err != nil || active {
		t.Fatalf("deactivated manager lookup: %v, %v", active, err)
	}
}

func newAuthTestDB(t *testing.T) (context.Context, *sqlx.DB) {
	t.Helper()
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set TEST_POSTGRES_DSN to run PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	admin, err := sqlx.ConnectContext(ctx, "pgx", dsn)
	if err != nil {
		t.Fatal("could not connect to test PostgreSQL")
	}
	t.Cleanup(func() { admin.Close() })
	schema := fmt.Sprintf("auth_test_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create test schema: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := admin.ExecContext(cleanupCtx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("remove test schema: %v", err)
		}
	})
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("could not parse test PostgreSQL connection settings")
	}
	cfg.RuntimeParams["search_path"] = schema
	db := sqlx.NewDb(stdlib.OpenDB(*cfg), "pgx")
	t.Cleanup(func() { db.Close() })
	for _, migration := range []string{"000001_init_schema.up.sql", "000003_create_contacts_and_chats.up.sql", "000011_auth_and_access_logs.up.sql", "000016_chat_tags.up.sql"} {
		content, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", migration))
		if err != nil {
			t.Fatal(err)
		}
		tx, err := db.BeginTxx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, string(content)); err != nil {
			rollbackErr := tx.Rollback()
			t.Fatalf("apply %s: %v (rollback: %v)", migration, err, rollbackErr)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit %s: %v", migration, err)
		}
	}
	return ctx, db
}
