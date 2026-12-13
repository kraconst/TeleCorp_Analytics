package sim

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/jmoiron/sqlx"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
	"github.com/kraconst/GO_server/internal/usecase"
)

// Give the application migrations their own database: pg_trgm is shared by all
// schemas in a database, and other packages run their tests concurrently.
func newRunnerTestDB(t *testing.T) *sqlx.DB {
	t.Helper()
	dsn := os.Getenv("TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set TEST_POSTGRES_DSN to run PostgreSQL integration tests")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("could not parse test PostgreSQL connection settings")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	admin := sqlx.NewDb(stdlib.OpenDB(*cfg), "pgx")
	t.Cleanup(func() { admin.Close() })
	name := fmt.Sprintf("sim_runner_test_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create disposable database: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(ctx, "DROP DATABASE "+name); err != nil {
			t.Errorf("drop disposable database: %v", err)
		}
	})
	cfg.Database = name
	db := sqlx.NewDb(stdlib.OpenDB(*cfg), "pgx")
	t.Cleanup(func() { db.Close() })
	if err := postgres.RunMigrations(ctx, db, filepath.Join("..", "..", "migrations")); err != nil {
		t.Fatal(err)
	}
	return db
}

type runnerTestSummarizer struct{ calls int }

func (s *runnerTestSummarizer) AnalyzeChat(ctx context.Context, input usecase.AnalyzeChatInput) (*usecase.AIAnalysisResult, error) {
	if len(input.Messages) == 0 {
		return nil, fmt.Errorf("empty summary input")
	}
	s.calls++
	status := domain.ChatStatusNegotiation
	return &usecase.AIAnalysisResult{Topic: "Тест", Risk: domain.RiskLow, SuggestedStatus: &status, AlertTypes: []domain.AlertType{domain.AlertTypeComplaint}}, nil
}

func TestRunScriptPostgres(t *testing.T) {
	db := newRunnerTestDB(t)
	ctx := t.Context()
	tokens, err := usecase.NewJWT(strings.Repeat("t", 32), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	auth := usecase.NewAuthUsecase(postgres.NewUserStorage(db), postgres.NewCompanyStorage(db), tokens)
	chats := usecase.NewChatUsecase(postgres.NewChatStorage(db), postgres.NewContactStorage(db), postgres.NewChatSummaryStorage(db), postgres.NewAccountStorage(db))
	summarizer := new(runnerTestSummarizer)
	options := RunOptions{CompanyName: "Sandbox", EmailSuffix: "first", Days: 5, Tokens: tokens, Summarizer: summarizer, SkipAI: true}
	first, err := RunScript(ctx, db, options)
	if err != nil {
		t.Fatal(err)
	}
	checkRunnerImport(t, db, first)
	manager := checkRunnerCredentials(t, auth, chats, first)
	if summarizer.calls != 0 || len(first.Summaries) != 0 {
		t.Fatal("AI called with SkipAI")
	}

	// Leave overdue chats in the first company with no alerts. The next sandbox
	// should only evaluate its own chats.
	if _, err := db.ExecContext(ctx, "DELETE FROM alerts WHERE company_id=$1", first.CompanyID); err != nil {
		t.Fatal(err)
	}
	options.EmailSuffix = "second"
	options.Tokens = nil
	options.SkipAI = false
	second, err := RunScript(ctx, db, options)
	if err != nil {
		t.Fatal(err)
	}
	if second.CompanyID == first.CompanyID {
		t.Fatal("runs reused company")
	}
	checkRunnerImport(t, db, second)
	checkRunnerCredentials(t, auth, chats, second)
	if summarizer.calls != 10 || len(second.Summaries) != 10 {
		t.Fatalf("calls=%d, summaries=%d", summarizer.calls, len(second.Summaries))
	}
	if _, err := chats.ListByCompany(manager, second.CompanyID, nil, nil); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("cross-company access: %v", err)
	}
	checkRunnerCount(t, db, first.CompanyID, 0, "SELECT count(*) FROM alerts WHERE company_id=$1")
	checkRunnerCount(t, db, second.CompanyID, 10, "SELECT count(*) FROM alerts WHERE company_id=$1 AND type='complaint'")
	checkRunnerCount(t, db, second.CompanyID, 10, "SELECT count(*) FROM chats c JOIN accounts a ON a.id=c.account_id JOIN chat_summaries s ON s.chat_id=c.id WHERE a.company_id=$1 AND c.status='negotiation' AND c.status_source='auto'")
}

func checkRunnerCount(t *testing.T, db *sqlx.DB, companyID int64, want int, query string) {
	t.Helper()
	var got int
	if err := db.GetContext(t.Context(), &got, query, companyID); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("%s: got %d, want %d", query, got, want)
	}
}

func checkRunnerImport(t *testing.T, db *sqlx.DB, r RunResult) {
	t.Helper()
	if len(r.AccountIDs) != 5 || r.ChatsImported != 10 || len(r.ChatIDs) != 10 || len(r.Managers) != 5 || len(r.Ratings) != 5 {
		t.Fatalf("accounts=%d, imported=%d, chat IDs=%d, managers=%d, ratings=%d", len(r.AccountIDs), r.ChatsImported, len(r.ChatIDs), len(r.Managers), len(r.Ratings))
	}
	if r.Dashboard == nil || r.Dashboard.MessagesIn != 20 || r.Dashboard.MessagesOut != 18 || r.Dashboard.UnansweredChats != 2 {
		t.Fatalf("unexpected dashboard: %+v", r.Dashboard)
	}
	checkRunnerCount(t, db, r.CompanyID, 5, "SELECT count(*) FROM accounts WHERE company_id=$1 AND status='active'")
	checkRunnerCount(t, db, r.CompanyID, 10, "SELECT count(*) FROM contacts WHERE company_id=$1")
	checkRunnerCount(t, db, r.CompanyID, 38, "SELECT count(*) FROM messages m JOIN chats c ON c.id=m.chat_id JOIN accounts a ON a.id=c.account_id WHERE a.company_id=$1")
	checkRunnerCount(t, db, r.CompanyID, 2, "SELECT count(*) FROM alerts al JOIN chats c ON c.id=al.chat_id WHERE al.company_id=$1 AND al.type='no_reply' AND al.resolved_at IS NULL AND c.awaiting_reply_since IS NOT NULL")
}

func TestRunScriptReportsCommittedChatsOnImportFailure(t *testing.T) {
	db := newRunnerTestDB(t)
	ctx := t.Context()
	// Reject one dialog of the second account. The first account and the
	// other dialog of the second account should still commit their imports.
	if _, err := db.ExecContext(ctx, "ALTER TABLE contacts ADD CHECK (telegram_user_id <> 4)"); err != nil {
		t.Fatal(err)
	}
	result, err := RunScript(ctx, db, RunOptions{CompanyName: "Partial sandbox"})
	if err == nil || result.CompanyID == 0 {
		t.Fatalf("company=%d, error=%v; want a partially created company", result.CompanyID, err)
	}
	if result.ChatsImported != 3 {
		t.Fatalf("reported %d imported chats, want 3", result.ChatsImported)
	}
	checkRunnerCount(t, db, result.CompanyID, result.ChatsImported, "SELECT count(*) FROM chats c JOIN accounts a ON a.id=c.account_id WHERE a.company_id=$1")
}

func TestRunScriptPreflightAvoidsProviderCalls(t *testing.T) {
	db := newRunnerTestDB(t)
	ctx := t.Context()
	var calls atomic.Int64
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(provider.Close)
	generator, err := NewLLMGenerator(provider.URL, "test-key", "test-model", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO users (company_id, email, password_hash)
		VALUES (1, 'OWNER-reserved@sandbox.invalid', ''), (1, 'FAST_PRO-manager-only@sandbox.invalid', '')`); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, companyName, suffix string
		want                      error
	}{
		{name: "invalid name", companyName: " \t ", suffix: "invalid", want: domain.ErrValidation},
		{name: "owner conflict", companyName: "Sandbox", suffix: "reserved", want: domain.ErrConflict},
		{name: "manager conflict", companyName: "Sandbox", suffix: "manager-only", want: domain.ErrConflict},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := RunScript(ctx, db, RunOptions{
				CompanyName: tc.companyName, EmailSuffix: tc.suffix, ReplyGenerator: generator,
			})
			if !errors.Is(err, tc.want) || result.CompanyID != 0 {
				t.Fatalf("company=%d, error=%v; want no company and %v", result.CompanyID, err, tc.want)
			}
		})
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("provider got %d calls for invalid inputs, want none", got)
	}
	checkRunnerCount(t, db, 1, 0, "SELECT count(*) FROM companies WHERE id <> $1")
}

// Exercise production login, claim verification and chat authorization using
// the credentials supplied by the runner in both provisioning modes.
func checkRunnerCredentials(t *testing.T, auth *usecase.AuthUsecase, chats *usecase.ChatUsecase, r RunResult) context.Context {
	t.Helper()
	ctx := t.Context()
	login := func(credentials Login, role domain.UserRole) context.Context {
		t.Helper()
		session, err := auth.Login(ctx, credentials.Email, credentials.Password)
		if err != nil {
			t.Fatal(err)
		}
		claims, err := auth.VerifyToken(session.Token)
		if err != nil || claims.Role != role || claims.CompanyID != r.CompanyID {
			t.Fatalf("invalid %s claims: %v", role, err)
		}
		return domain.WithAuthClaims(ctx, claims)
	}
	owner := login(r.Owner, domain.RoleOwner)
	all, err := chats.ListByCompany(owner, r.CompanyID, nil, nil)
	if err != nil || len(all) != 10 {
		t.Fatalf("owner sees %d chats: %v", len(all), err)
	}
	manager := login(r.Managers[0], domain.RoleManager)
	mine, err := chats.ListByCompany(manager, r.CompanyID, nil, nil)
	if err != nil || len(mine) != 2 {
		t.Fatalf("manager sees %d chats: %v", len(mine), err)
	}
	for _, c := range all {
		if c.ID != mine[0].ID && c.ID != mine[1].ID {
			if _, err := chats.GetByID(manager, r.CompanyID, c.ID); !errors.Is(err, domain.ErrForbidden) {
				t.Fatalf("other employee's chat: %v", err)
			}
			break
		}
	}
	return manager
}

// Retrying the same explicit suffix concurrently must leave exactly one
// populated sandbox, even when provisioning without a token issuer.
func TestRunScriptConcurrentFallbackPostgres(t *testing.T) {
	db := newRunnerTestDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	options := RunOptions{CompanyName: "Concurrent sandbox", EmailSuffix: "same", Days: 5}
	type outcome struct {
		result RunResult
		err    error
	}
	start := make(chan struct{})
	finished := make(chan outcome, 2)
	for range 2 {
		go func() {
			<-start
			r, err := RunScript(ctx, db, options)
			finished <- outcome{r, err}
		}()
	}
	close(start)
	var winner RunResult
	var successes, conflicts int
	for range 2 {
		run := <-finished
		switch {
		case run.err == nil:
			winner = run.result
			successes++
		case errors.Is(run.err, domain.ErrConflict):
			conflicts++
		default:
			t.Errorf("unexpected concurrent run error: %v", run.err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("successes=%d conflicts=%d; want 1 each", successes, conflicts)
	}
	var companies int
	if err := db.GetContext(ctx, &companies, "SELECT count(*) FROM companies WHERE name=$1", options.CompanyName); err != nil {
		t.Fatal(err)
	}
	if companies != 1 {
		t.Fatalf("created %d sandbox companies, want 1", companies)
	}
	checkRunnerImport(t, db, winner)
}
