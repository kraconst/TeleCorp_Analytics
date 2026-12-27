package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

type AccountDailyStatsStorage struct {
	db *sqlx.DB
}

func NewAccountDailyStatsStorage(db *sqlx.DB) *AccountDailyStatsStorage {
	return &AccountDailyStatsStorage{db: db}
}

func (s *AccountDailyStatsStorage) Upsert(ctx context.Context, stats domain.AccountDailyStats) error {
	query := `
		INSERT INTO account_daily_stats (account_id, day, messages_in, messages_out, active_chats, new_contacts, avg_response_time, response_count)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (account_id, day)
		DO UPDATE SET
			messages_in = EXCLUDED.messages_in,
			messages_out = EXCLUDED.messages_out,
			active_chats = EXCLUDED.active_chats,
			new_contacts = EXCLUDED.new_contacts,
			avg_response_time = EXCLUDED.avg_response_time,
			response_count = EXCLUDED.response_count
	`
	_, err := s.db.ExecContext(ctx, query,
		stats.AccountID,
		stats.Day.Format("2006-01-02"),
		stats.MessagesIn,
		stats.MessagesOut,
		stats.ActiveChats,
		stats.NewContacts,
		int64(stats.AvgResponseTime),
		stats.ResponseCount,
	)
	if err != nil {
		return mapPgError(fmt.Errorf("upsert account daily stats: %w", err))
	}
	return nil
}

func (s *AccountDailyStatsStorage) IncrementCounters(ctx context.Context, accountID int64, day time.Time, messagesIn, messagesOut, newContacts int) error {
	return incrementAccountDailyStats(ctx, s.db, accountID, day, messagesIn, messagesOut, newContacts)
}

func incrementAccountDailyStats(ctx context.Context, db sqlx.ExecerContext, accountID int64, day time.Time, messagesIn, messagesOut, newContacts int) error {
	query := `
		INSERT INTO account_daily_stats (account_id, day, messages_in, messages_out, active_chats, new_contacts, avg_response_time)
		VALUES ($1, $2, $3, $4, 0, $5, 0)
		ON CONFLICT (account_id, day)
		DO UPDATE SET
			messages_in = account_daily_stats.messages_in + EXCLUDED.messages_in,
			messages_out = account_daily_stats.messages_out + EXCLUDED.messages_out,
			new_contacts = account_daily_stats.new_contacts + EXCLUDED.new_contacts
	`
	_, err := db.ExecContext(ctx, query,
		accountID,
		day.Format("2006-01-02"),
		messagesIn,
		messagesOut,
		newContacts,
	)
	if err != nil {
		return mapPgError(fmt.Errorf("increment account daily stats counters: %w", err))
	}
	return nil
}

func (s *AccountDailyStatsStorage) GetByAccountAndDateRange(ctx context.Context, companyID, accountID int64, from, to time.Time) ([]domain.AccountDailyStats, error) {
	query := effectiveAccountDailyStatsCTE + `
		SELECT s.account_id, s.day, s.messages_in, s.messages_out, s.active_chats, s.new_contacts, s.avg_response_time, s.response_count
		FROM effective_account_daily_stats s
		ORDER BY s.day ASC
	`
	stats := make([]domain.AccountDailyStats, 0)
	err := s.db.SelectContext(ctx, &stats, query, companyID, from.Format(time.DateOnly), to.Format(time.DateOnly), accountID)
	if err != nil {
		return nil, mapPgError(fmt.Errorf("get account daily stats by account and range: %w", err))
	}
	return stats, nil
}

func (s *AccountDailyStatsStorage) GetByCompanyAndDateRange(ctx context.Context, companyID int64, from, to time.Time) ([]domain.AccountDailyStats, error) {
	query := effectiveAccountDailyStatsCTE + `
		SELECT s.account_id, s.day, s.messages_in, s.messages_out, s.active_chats, s.new_contacts, s.avg_response_time, s.response_count
		FROM effective_account_daily_stats s
		ORDER BY s.day ASC, s.account_id ASC
	`
	stats := make([]domain.AccountDailyStats, 0)
	err := s.db.SelectContext(ctx, &stats, query, companyID, from.Format(time.DateOnly), to.Format(time.DateOnly), nil)
	if err != nil {
		return nil, mapPgError(fmt.Errorf("get account daily stats by company and range: %w", err))
	}
	return stats, nil
}

// Cast before multiplying to avoid bigint overflow. DIV truncates partial
// nanoseconds consistently with the per-account calculation.
const weightedResponseTimeSQL = `COALESCE(DIV(
				SUM(s.avg_response_time::numeric * s.response_count),
				NULLIF(SUM(s.response_count), 0)
			), 0)::bigint`

func (s *AccountDailyStatsStorage) GetDashboard(ctx context.Context, companyID int64, from, to time.Time) (*domain.DashboardStats, error) {
	query := effectiveAccountDailyStatsCTE + `
		SELECT
			COALESCE(SUM(s.messages_in), 0) AS messages_in,
			COALESCE(SUM(s.messages_out), 0) AS messages_out,
			COALESCE((
				SELECT MAX(day_active)
				FROM (
					SELECT SUM(sub_s.active_chats) AS day_active
					FROM effective_account_daily_stats sub_s
					GROUP BY sub_s.day
				) daily_totals
			), 0) AS active_chats,
			COALESCE(SUM(s.new_contacts), 0) AS new_contacts,
			` + weightedResponseTimeSQL + ` AS avg_response_time,
			COALESCE(SUM(s.response_count), 0) AS response_count,
			(
				SELECT COUNT(*)
				FROM chats c
				JOIN accounts acc ON acc.id = c.account_id
				JOIN companies comp ON comp.id = acc.company_id
				WHERE acc.company_id = $1
				  AND c.awaiting_reply_since IS NOT NULL
				  AND NOT EXISTS (
				      SELECT 1 FROM confirmed_personal_chats p WHERE p.chat_id = c.id AND p.company_id = acc.company_id
				  )
				  AND NOW() - c.awaiting_reply_since > (comp.no_reply_threshold / 1000000000.0) * INTERVAL '1 second'
			) AS unanswered_chats
		FROM effective_account_daily_stats s
	`
	var res domain.DashboardStats
	err := s.db.GetContext(ctx, &res, query, companyID, from.Format(time.DateOnly), to.Format(time.DateOnly), nil)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &domain.DashboardStats{}, nil
		}
		return nil, mapPgError(fmt.Errorf("get dashboard stats: %w", err))
	}
	return &res, nil
}

func (s *AccountDailyStatsStorage) GetAccountRatings(ctx context.Context, companyID int64, from, to time.Time) ([]domain.AccountRating, error) {
	query := effectiveAccountDailyStatsCTE + `
		SELECT
			a.id AS account_id,
			a.username,
			COALESCE(e.name, '') AS employee_name,
			COALESCE(SUM(s.messages_in), 0) AS messages_in,
			COALESCE(SUM(s.messages_out), 0) AS messages_out,
			COALESCE(SUM(s.messages_in + s.messages_out), 0) AS total_messages,
			COALESCE(MAX(s.active_chats), 0) AS active_chats,
			COALESCE(SUM(s.new_contacts), 0) AS new_contacts,
			` + weightedResponseTimeSQL + ` AS avg_response_time
		FROM accounts a
		LEFT JOIN employees e ON a.employee_id = e.id AND e.company_id = a.company_id
		LEFT JOIN effective_account_daily_stats s ON s.account_id = a.id
		WHERE a.company_id = $1
		GROUP BY a.id, a.username, e.name
		ORDER BY total_messages DESC, a.id ASC
	`
	ratings := make([]domain.AccountRating, 0)
	err := s.db.SelectContext(ctx, &ratings, query, companyID, from.Format(time.DateOnly), to.Format(time.DateOnly), nil)
	if err != nil {
		return nil, mapPgError(fmt.Errorf("get account ratings: %w", err))
	}
	return ratings, nil
}
