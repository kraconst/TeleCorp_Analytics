package postgres

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

// Employee keys have already been applied at the event timestamp in eligible.
// Compute the peak before pagination so every page describes the same day.
const metricChatsSQL = metricEventsSQL + `, selected AS (
    SELECT day, chat_id, kind, duration FROM expanded
    WHERE group_key IS NOT DISTINCT FROM
          CASE WHEN $6 <> 'employee' THEN NULLIF($12, '') END
 ), cached AS (
    -- Match GetDashboard's effective_account_daily_stats. With personal chats
    -- it rebuilds daily counts from the same working messages as selected.
    SELECT 1 WHERE $6 = 'none' AND ` + metricUnfilteredSQL + `
      AND NOT $13 AND NOT ('max_response_time' = ANY($14::text[]))
      AND NOT EXISTS (SELECT 1 FROM confirmed_personal_chats WHERE company_id = $1)
 ), daily_active AS (
    SELECT s.day, SUM(s.active_chats) AS active
    FROM account_daily_stats s JOIN accounts a ON a.id = s.account_id AND a.company_id = $1
    WHERE EXISTS (SELECT 1 FROM cached) AND s.day BETWEEN $2::date AND $3::date
    GROUP BY s.day
    UNION ALL
    SELECT day, COUNT(DISTINCT chat_id) FROM selected
    WHERE NOT EXISTS (SELECT 1 FROM cached) AND kind IN ('in', 'out')
    GROUP BY day
 ), peak AS (
    SELECT day FROM daily_active
    WHERE 'active_chats' = ANY($14) AND active > 0
    ORDER BY active DESC, day LIMIT 1
 ), sources AS (
    SELECT DISTINCT chat_id FROM selected
    WHERE chat_id > $15 AND (
        (kind = 'in' AND 'messages_in' = ANY($14))
        OR (kind = 'out' AND 'messages_out' = ANY($14))
        OR (kind IN ('in','out') AND 'total_messages' = ANY($14))
        OR (kind IN ('in','out') AND day = (SELECT day FROM peak))
        OR (duration IS NOT NULL AND 'avg_response_time' = ANY($14))
        OR ('max_response_time' = ANY($14) AND duration = (SELECT MAX(duration) FROM selected))
        OR (kind = 'contact' AND 'new_contacts' = ANY($14))
        OR (kind = 'overdue' AND 'unanswered_chats' = ANY($14))
        OR kind = 'chat'
        OR (kind = 'alert' AND 'alerts_count' = ANY($14))
    )
    ORDER BY chat_id LIMIT $16
 )
 SELECT s.chat_id, c.name AS contact_name, w.account_label
 FROM sources s JOIN working w ON w.id = s.chat_id
 JOIN contacts c ON c.id = w.contact_id AND c.company_id = $1
 ORDER BY s.chat_id`

func (s *AccountDailyStatsStorage) GetMetricChats(ctx context.Context, companyID int64, q domain.MetricChatQuery) ([]domain.MetricChat, error) {
	chats := make([]domain.MetricChat, 0)
	keys := make([]string, len(q.Metrics))
	for i, key := range q.Metrics {
		keys[i] = string(key)
	}
	err := s.db.SelectContext(ctx, &chats, metricChatsSQL, companyID, q.From.Format(time.DateOnly), q.To.Format(time.DateOnly),
		q.Filters.AccountIDs, q.Filters.EmployeeIDs, q.GroupBy, slices.Contains(q.Metrics, domain.MetricUnansweredChats),
		q.Filters.Statuses, q.Filters.TagIDs, q.Filters.AlertTypes,
		slices.Contains(q.Metrics, domain.MetricAlertsCount), q.GroupKey,
		slices.Contains(q.Metrics, domain.MetricTotalChats) || slices.Contains(q.Metrics, domain.MetricOverdueShare),
		keys, q.AfterID, q.Limit)
	if err != nil {
		return nil, mapPgError(fmt.Errorf("get metric chats: %w", err))
	}
	return chats, nil
}
