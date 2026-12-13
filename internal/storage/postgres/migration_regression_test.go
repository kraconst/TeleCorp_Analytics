package postgres_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"
)

func TestSeedMigrationRollbackPreservesCompanyData(t *testing.T) {
	ctx, tx := migrationTestTransaction(t)
	createMigrationTestSchema(t, ctx, tx, "seed")
	applyMigrationFile(t, ctx, tx, "000001_init_schema.up.sql")
	execMigrationSQL(t, ctx, tx, `
		INSERT INTO companies (id, name) VALUES (1, 'Existing company');
		INSERT INTO employees (id, company_id, name) VALUES (1, 1, 'Existing employee');
	`)
	applyMigrationFile(t, ctx, tx, "000007_seed_initial_data.up.sql")
	execMigrationSQL(t, ctx, tx, `
		INSERT INTO accounts (company_id, employee_id, phone) VALUES (1, 1, '+10000000001');
		INSERT INTO account_assignments (account_id, employee_id)
		SELECT id, employee_id FROM accounts WHERE company_id = 1;
	`)

	applyMigrationFile(t, ctx, tx, "000007_seed_initial_data.down.sql")
	var count int
	err := tx.GetContext(ctx, &count, `
		SELECT count(*)
		FROM companies c
		JOIN employees e ON e.company_id = c.id
		JOIN accounts a ON a.company_id = c.id AND a.employee_id = e.id
		JOIN account_assignments aa ON aa.account_id = a.id AND aa.employee_id = e.id
		WHERE c.name = 'Existing company' AND e.name = 'Existing employee'
	`)
	if err != nil || count != 1 {
		t.Fatalf("rollback must preserve the company and its account assignments: count=%d, err=%v", count, err)
	}
}

func TestAccountConstraintMigrationsScopeAndRepair(t *testing.T) {
	ctx, tx := migrationTestTransaction(t)
	first := createMigrationTestSchema(t, ctx, tx, "first")
	applyMigrationFile(t, ctx, tx, "000001_init_schema.up.sql")
	applyMigrationFile(t, ctx, tx, "000008_account_constraints_and_assignments.up.sql")

	createMigrationTestSchema(t, ctx, tx, "second")
	applyMigrationFile(t, ctx, tx, "000001_init_schema.up.sql")
	applyMigrationFile(t, ctx, tx, "000008_account_constraints_and_assignments.up.sql")
	checkAccountConstraints(t, ctx, tx, 2)

	// Simulate an already applied 000008 that skipped constraints in this schema.
	execMigrationSQL(t, ctx, tx, `
		ALTER TABLE accounts DROP CONSTRAINT uq_accounts_company_phone, DROP CONSTRAINT chk_accounts_status;
	`)
	applyMigrationFile(t, ctx, tx, "000013_repair_account_constraints.up.sql")
	checkAccountConstraints(t, ctx, tx, 2)
	applyMigrationFile(t, ctx, tx, "000013_repair_account_constraints.down.sql")
	checkAccountConstraints(t, ctx, tx, 2)
	applyMigrationFile(t, ctx, tx, "000013_repair_account_constraints.up.sql")
	checkAccountConstraints(t, ctx, tx, 2)
	applyMigrationFile(t, ctx, tx, "000008_account_constraints_and_assignments.down.sql")
	checkAccountConstraints(t, ctx, tx, 0)

	execMigrationSQL(t, ctx, tx, "SET LOCAL search_path TO "+first)
	checkAccountConstraints(t, ctx, tx, 2)
}

func migrationTestTransaction(t *testing.T) (context.Context, *sqlx.Tx) {
	t.Helper()
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set TEST_POSTGRES_DSN to run PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	db, err := sqlx.ConnectContext(ctx, "pgx", dsn)
	if err != nil {
		t.Fatal("could not connect to test PostgreSQL")
	}
	t.Cleanup(func() { db.Close() })
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		t.Fatalf("begin test transaction: %v", err)
	}
	t.Cleanup(func() { tx.Rollback() })
	return ctx, tx
}

func createMigrationTestSchema(t *testing.T, ctx context.Context, tx *sqlx.Tx, suffix string) string {
	t.Helper()
	schema := fmt.Sprintf("migration_test_%d_%s", time.Now().UnixNano(), suffix)
	execMigrationSQL(t, ctx, tx, "CREATE SCHEMA "+schema)
	execMigrationSQL(t, ctx, tx, "SET LOCAL search_path TO "+schema)
	return schema
}

func applyMigrationFile(t *testing.T, ctx context.Context, tx *sqlx.Tx, name string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", name))
	if err != nil {
		t.Fatalf("read migration %s: %v", name, err)
	}
	if _, err := tx.ExecContext(ctx, string(raw)); err != nil {
		t.Fatalf("apply migration %s: %v", name, err)
	}
}

func execMigrationSQL(t *testing.T, ctx context.Context, tx *sqlx.Tx, query string) {
	t.Helper()
	if _, err := tx.ExecContext(ctx, query); err != nil {
		t.Fatalf("migration test SQL failed: %v", err)
	}
}

func checkAccountConstraints(t *testing.T, ctx context.Context, tx *sqlx.Tx, want int) {
	t.Helper()
	var count int
	err := tx.GetContext(ctx, &count, `
		SELECT count(*) FROM pg_constraint
		WHERE conrelid = 'accounts'::regclass
		AND conname IN ('uq_accounts_company_phone', 'chk_accounts_status')
	`)
	if err != nil || count != want {
		t.Fatalf("account constraints: count=%d, want=%d, err=%v", count, want, err)
	}
}
