package sim

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
	"github.com/kraconst/GO_server/internal/usecase"
)

// RunOptions configures a new sandbox. A nil ReplyGenerator uses scripted replies.
type RunOptions struct {
	CompanyName        string
	EmailSuffix        string
	Days               int
	Tokens             *usecase.JWT
	ReplyGenerator     *LLMGenerator
	Summarizer         usecase.ChatSummarizer
	MaxSummaryMessages int
	SkipAI             bool
}

// Login is a generated sandbox credential. Only the intended CLI should display it.
type Login struct {
	Email      string
	Password   string
	EmployeeID int64
}

type RunResult struct {
	CompanyID  int64
	Owner      Login
	Managers   []Login
	AccountIDs []int64
	// ChatsImported counts committed imports, including those preceding an error.
	ChatsImported int
	// ChatIDs is populated by the lookup after all account imports.
	ChatIDs   []int64
	Dashboard *domain.DashboardStats
	Ratings   []domain.AccountRating
	Alerts    []domain.Alert
	Summaries []domain.ChatSummary
}

// RunScript imports scenario dialogs into a new company in an already migrated database.
// If a later operation fails it returns the progress committed so far.
func RunScript(ctx context.Context, db *sqlx.DB, opts RunOptions) (RunResult, error) {
	var result RunResult
	if db == nil || db.DB == nil {
		return result, fmt.Errorf("sandbox database is required")
	}
	if _, ok := domain.AuthClaimsFrom(ctx); ok {
		return result, domain.ErrForbidden
	}
	now := time.Now().UTC()
	if opts.Days == 0 {
		opts.Days = 5
	}
	if opts.CompanyName == "" {
		opts.CompanyName = "Demo Sandbox Corp"
	}
	company, err := newSandboxCompany(opts.CompanyName)
	if err != nil {
		return result, err
	}
	suffix := strings.ToLower(strings.TrimSpace(opts.EmailSuffix))
	if suffix == "" {
		suffix = strconv.FormatInt(now.UnixMilli(), 36) + "-" + strings.ToLower(rand.Text()[:6])
	}
	profiles := Personas()
	scripts := make([][]Dialog, len(profiles))
	logins := make([]Login, len(profiles))
	owner, err := newLogin("owner", suffix)
	if err != nil {
		return result, err
	}
	for i, p := range profiles {
		logins[i], err = newLogin(p.Key, suffix)
		if err != nil {
			return result, err
		}
	}
	seed := newSeeder(db, opts.Tokens)
	if err := seed.checkLoginsAvailable(ctx, append(logins, owner)); err != nil {
		return result, err
	}
	var nextContactID int64 = 1
	for i, p := range profiles {
		for j, scenario := range p.Scenarios {
			messages, err := p.ScriptHistory(j, opts.Days, now, domain.DefaultNoReplyThreshold)
			if err != nil {
				return result, fmt.Errorf("prepare %s scenario %d: %w", p.Key, j, err)
			}
			if opts.ReplyGenerator != nil {
				for i := range messages {
					if messages[i].Direction != domain.MessageDirectionOut {
						continue
					}
					reply, err := opts.ReplyGenerator.Reply(ctx, p.SystemPrompt, messages[:i])
					if err != nil {
						return result, fmt.Errorf("generate reply %d for %s scenario %d: %w", i+1, p.Key, j+1, err)
					}
					messages[i].Text = reply
				}
			}
			dialog := Dialog{Meta: usecase.TelegramDialog{TelegramUserID: nextContactID, Name: scenario.ClientName}, Messages: messages}
			scripts[i] = append(scripts[i], dialog)
			nextContactID++
		}
	}
	if err := seed.owner(ctx, &result, company, owner); err != nil {
		return result, fmt.Errorf("create sandbox owner: %w", err)
	}
	client := NewClient()
	syncer := usecase.NewSyncUsecase(postgres.NewTelegramSyncStorage(db), client, usecase.SyncOptions{})
	for i, p := range profiles {
		if err := seed.manager(ctx, &result, p, logins[i]); err != nil {
			return result, fmt.Errorf("create %s: %w", p.Key, err)
		}
		accountID := result.AccountIDs[len(result.AccountIDs)-1]
		if err := client.SetAccount(result.CompanyID, accountID, scripts[i]); err != nil {
			return result, fmt.Errorf("load dialogs for %s: %w", p.Key, err)
		}
		progress, err := syncer.SyncAccount(ctx, result.CompanyID, accountID)
		result.ChatsImported += progress.ChatsProcessed
		if err != nil {
			return result, fmt.Errorf("sync account %d (%d chats, %d messages committed): %w", accountID, progress.ChatsProcessed, progress.NewMessages, err)
		}
	}
	chats := postgres.NewChatStorage(db)
	imported, err := chats.ListByCompany(ctx, result.CompanyID, nil, nil)
	if err != nil {
		return result, fmt.Errorf("list imported chats: %w", err)
	}
	for _, chat := range imported {
		result.ChatIDs = append(result.ChatIDs, chat.ID)
	}
	alerts := usecase.NewAlertUsecase(companyAlertStore{AlertStorage: postgres.NewAlertStorage(db), db: db, companyID: result.CompanyID}, chats, seed.accounts)
	if created, err := alerts.CheckNoReplyAlerts(ctx); err != nil {
		return result, fmt.Errorf("check no-reply alerts (%d created): %w", created, err)
	}
	stats := usecase.NewAccountDailyStatsUsecase(postgres.NewAccountDailyStatsStorage(db), seed.accounts)
	from := now.AddDate(0, 0, -opts.Days).Truncate(24 * time.Hour)
	result.Dashboard, err = stats.GetDashboard(ctx, result.CompanyID, from, now)
	if err != nil {
		return result, fmt.Errorf("sandbox dashboard: %w", err)
	}
	result.Ratings, err = stats.GetAccountRatings(ctx, result.CompanyID, from, now)
	if err != nil {
		return result, fmt.Errorf("sandbox ratings: %w", err)
	}
	var summaryErr error
	if opts.Summarizer != nil && !opts.SkipAI {
		// Generate persists summaries even when the analysis callback fails. Report both outcomes.
		var applyErr error
		handler := usecase.AIAnalysisHandler(func(ctx context.Context, companyID, chatID int64, res *usecase.AIAnalysisResult) error {
			applyErr = alerts.ApplyAIAnalysis(ctx, companyID, chatID, res)
			return applyErr
		})
		summaries := usecase.NewChatSummaryUsecaseWithAI(postgres.NewChatSummaryStorage(db), chats, seed.accounts, postgres.NewMessageStorage(db), opts.Summarizer, handler, opts.MaxSummaryMessages)
		for _, id := range result.ChatIDs {
			applyErr = nil
			summary, err := summaries.Generate(ctx, result.CompanyID, id, true)
			if summary != nil {
				result.Summaries = append(result.Summaries, *summary)
			}
			if err = errors.Join(err, applyErr); err != nil {
				summaryErr = errors.Join(summaryErr, fmt.Errorf("generate summary for chat %d: %w", id, err))
			}
			if ctx.Err() != nil {
				break
			}
		}
	}
	result.Alerts, err = alerts.ListActiveByCompany(ctx, result.CompanyID)
	return result, errors.Join(summaryErr, err)
}

func newLogin(key, suffix string) (Login, error) {
	email := key + "-" + suffix + "@sandbox.invalid"
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || len(key)+1+len(suffix) > 64 {
		return Login{}, fmt.Errorf("%w: invalid sandbox email suffix", domain.ErrValidation)
	}
	return Login{Email: email, Password: rand.Text()}, nil
}

// CheckNoReplyAlerts normally scans every tenant. Select only this run's candidates
// while using the regular usecase and PostgreSQL implementation for alert creation.
type companyAlertStore struct {
	*postgres.AlertStorage
	db        *sqlx.DB
	companyID int64
}

func (s companyAlertStore) FindExpiredNoReplyChats(ctx context.Context) ([]domain.NoReplyChat, error) {
	const query = `SELECT a.company_id, c.id AS chat_id
 FROM chats c JOIN accounts a ON a.id=c.account_id JOIN companies comp ON comp.id=a.company_id
 WHERE a.company_id=$1 AND comp.no_reply_threshold >= 0
 AND NOW()-c.awaiting_reply_since > (comp.no_reply_threshold/1000000000.0)*INTERVAL '1 second'
 AND NOT EXISTS (SELECT 1 FROM alerts al WHERE al.chat_id=c.id AND al.type=$2 AND al.resolved_at IS NULL)
 ORDER BY c.awaiting_reply_since, c.id`
	var candidates []domain.NoReplyChat
	err := s.db.SelectContext(ctx, &candidates, query, s.companyID, domain.AlertTypeNoReply)
	return candidates, err
}
