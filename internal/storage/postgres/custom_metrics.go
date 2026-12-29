package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

const maxEmployeeMetricRows = 200

const employeeMetricScopeSQL = `
	WITH bounds AS (
		SELECT id, timezone, no_reply_threshold,
		       $2::date::timestamp AT TIME ZONE timezone AS start_at,
		       ($3::date + 1)::timestamp AT TIME ZONE timezone AS end_at
		FROM companies WHERE id = $1
	), history AS (
		SELECT h.account_id, h.employee_id, e.name, h.from_time, h.to_time,
		       h.from_time < b.end_at AND (h.to_time IS NULL OR h.to_time > b.start_at) AS in_range,
		       LEAD(h.from_time) OVER (PARTITION BY h.account_id ORDER BY h.from_time, h.employee_id) AS next_start
		FROM bounds b
		JOIN accounts a ON a.company_id = b.id
		JOIN account_assignments h ON h.account_id = a.id
		JOIN employees e ON e.id = h.employee_id AND e.company_id = b.id
		WHERE (COALESCE(cardinality($4::bigint[]), 0) = 0 OR a.id = ANY($4))
		  AND (h.to_time IS NULL OR h.to_time > h.from_time)
		  AND ((h.from_time < b.end_at AND (h.to_time IS NULL OR h.to_time > b.start_at))
		       OR ($7::boolean AND h.from_time <= NOW() AND (h.to_time IS NULL OR h.to_time > NOW())))
	), periods AS (
		SELECT account_id, employee_id, name, from_time, to_time, in_range
		FROM history
		WHERE COALESCE(cardinality($5::bigint[]), 0) = 0 OR employee_id = ANY($5)
	), working AS MATERIALIZED (
		SELECT c.id, c.contact_id, a.id AS account_id, c.last_message_at,
		       c.awaiting_reply_since, b.timezone, b.no_reply_threshold, b.start_at, b.end_at,
		       ` + metricChatMatchesSQL + ` AS matches_filter
		FROM bounds b
		JOIN accounts a ON a.company_id = b.id
		JOIN chats c ON c.account_id = a.id
		JOIN contacts ct ON ct.id = c.contact_id AND ct.company_id = b.id
		WHERE NOT EXISTS (
			SELECT 1 FROM confirmed_personal_chats p WHERE p.company_id = b.id AND p.chat_id = c.id
		)
	)`

// Count each chat within the intersection of the local date range and the
// assignment. Only these counts need to reach the employee and total groups.
const employeeMessageCountsSQL = employeeMetricScopeSQL + `
	SELECT COALESCE(p.employee_id, 0) AS employee_id, COALESCE(MAX(p.name), '') AS employee_name,
	       SUM(m.incoming) AS messages_in, SUM(m.outgoing) AS messages_out,
	       EXISTS (SELECT 1 FROM history WHERE next_start < COALESCE(to_time, 'infinity')) AS overlapping
	FROM periods p
	LEFT JOIN working w ON w.account_id = p.account_id AND w.matches_filter
	CROSS JOIN LATERAL (
		SELECT COUNT(*) FILTER (WHERE direction = 'in') AS incoming,
		       COUNT(*) FILTER (WHERE direction = 'out') AS outgoing
		FROM messages
		-- A repeated midnight can resolve to its later occurrence. Keep the
		-- index range broad enough for both and match the full query's local day.
		WHERE chat_id = w.id AND sent_at >= GREATEST(w.start_at - INTERVAL '24 hours', p.from_time)
		  AND sent_at < LEAST(w.end_at, p.to_time)
		  AND (sent_at AT TIME ZONE w.timezone)::date BETWEEN $2::date AND $3::date
	) m
	WHERE p.in_range
	GROUP BY GROUPING SETS ((p.employee_id), ())
	HAVING COUNT(*) > 0
	ORDER BY p.employee_id NULLS FIRST
	LIMIT $6`

// Compute the reply clock and first working contact before applying assignee
// filters. In particular, the assignee at reply time owns the entire delay.
const employeeMetricsSQL = employeeMetricScopeSQL + `, first_contacts AS (
		SELECT DISTINCT ON (w.contact_id) w.account_id, w.matches_filter, COALESCE(m.sent_at, w.last_message_at) AS first_at
		FROM working w
		LEFT JOIN LATERAL (
			SELECT sent_at FROM messages WHERE chat_id = w.id ORDER BY sent_at LIMIT 1
		) m ON true
		ORDER BY w.contact_id, COALESCE(m.sent_at, w.last_message_at), w.id
	), message_context AS (
		SELECT w.account_id, m.chat_id, m.telegram_message_id, m.direction, m.sent_at,
		       (m.sent_at AT TIME ZONE w.timezone)::date AS day
		FROM working w JOIN messages m ON m.chat_id = w.id
		WHERE w.matches_filter AND w.account_id IN (SELECT account_id FROM periods WHERE in_range)
		  AND m.sent_at >= (($2::date - 30)::timestamp AT TIME ZONE w.timezone)
		  AND m.sent_at < w.end_at
	), ` + responseDurationsCTE + `, events AS (
		SELECT account_id, sent_at, day, chat_id, direction, duration, false AS new_contact, false AS overdue, false AS current_chat
		FROM responses WHERE day BETWEEN $2::date AND $3::date
		UNION ALL
		SELECT f.account_id, f.first_at, NULL, NULL, NULL, NULL, true, false, false
		FROM first_contacts f CROSS JOIN bounds b
		WHERE f.matches_filter AND f.first_at >= b.start_at AND f.first_at < b.end_at
		UNION ALL
		SELECT account_id, NOW(), NULL, NULL, NULL, NULL, false, true, false
		FROM working
		WHERE matches_filter AND NOW() - awaiting_reply_since > (no_reply_threshold / 1000000000.0) * INTERVAL '1 second'
		UNION ALL
		SELECT account_id, NOW(), NULL, NULL, NULL, NULL, false, false, true
		FROM working
		WHERE $11::boolean AND matches_filter
	), daily AS (
		-- Count distinct chats independently at each level: one transfer
		-- must not count the same chat twice in the daily company total.
		SELECT p.employee_id, p.account_id, p.from_time, p.to_time, MAX(p.name) AS employee_name,
		       COUNT(*) FILTER (WHERE ev.direction = 'in') AS incoming,
		       COUNT(*) FILTER (WHERE ev.direction = 'out') AS outgoing,
		       COUNT(DISTINCT ev.chat_id) AS active_chats,
		       COUNT(*) FILTER (WHERE ev.new_contact) AS new_contacts,
		       COUNT(ev.duration) AS responses,
		       SUM(EXTRACT(EPOCH FROM ev.duration)) AS response_seconds,
		       MAX(EXTRACT(EPOCH FROM ev.duration)) AS max_seconds,
		       COUNT(*) FILTER (WHERE ev.current_chat) AS total_chats,
		       COUNT(*) FILTER (WHERE ev.overdue) AS unanswered
		FROM periods p
		LEFT JOIN events ev ON ev.account_id = p.account_id AND ev.sent_at >= p.from_time
		     AND (p.to_time IS NULL OR ev.sent_at < p.to_time)
		WHERE p.in_range OR ev.overdue OR ev.current_chat
		GROUP BY ev.day, GROUPING SETS ((p.employee_id, p.account_id, p.from_time, p.to_time), (p.employee_id), ())
	)
	SELECT COALESCE(employee_id, 0) AS employee_id, COALESCE(MAX(employee_name), '') AS employee_name,
	       COALESCE(account_id, 0) AS account_id, COALESCE(from_time, 'epoch'::timestamptz) AS from_time, to_time,
	       SUM(incoming) AS messages_in, SUM(outgoing) AS messages_out, MAX(active_chats) AS active_chats,
	       SUM(new_contacts) AS new_contacts, SUM(responses) AS response_count,
	       COALESCE(SUM(response_seconds) / NULLIF(SUM(responses), 0), 0)::float8 AS avg_response_seconds,
	       COALESCE(MAX(max_seconds), 0)::float8 AS max_response_seconds,
	       SUM(total_chats) AS total_chats,
	       SUM(unanswered) AS unanswered_chats,
	       EXISTS (SELECT 1 FROM history WHERE next_start < COALESCE(to_time, 'infinity')) AS overlapping
	FROM daily
	WHERE account_id IS NULL OR cardinality($4) = 1
	GROUP BY employee_id, account_id, from_time, to_time
	ORDER BY from_time DESC NULLS FIRST, employee_id, account_id
	LIMIT $6`

func (s *AccountDailyStatsStorage) GetEmployeeMetrics(ctx context.Context, companyID int64, from, to time.Time, filters domain.MetricFilters) (*domain.EmployeeMetricRows, error) {
	var rows []struct {
		domain.AssignmentMetrics
		Overlapping bool `db:"overlapping"`
	}
	// One overall total plus two independently bounded lists and one overflow row.
	args := []any{companyID, from.Format(time.DateOnly),
		to.Format(time.DateOnly), filters.AccountIDs, filters.EmployeeIDs, 2*maxEmployeeMetricRows + 2, filters.IncludeCurrentOverdue || filters.IncludeCurrentChats,
		filters.Statuses, filters.TagIDs, filters.AlertTypes}
	query := employeeMetricsSQL
	if filters.MessageCountsOnly && len(filters.AccountIDs) != 1 {
		query = employeeMessageCountsSQL
	} else {
		args = append(args, filters.IncludeCurrentChats)
	}
	err := s.db.SelectContext(ctx, &rows, query, args...)
	if err != nil {
		return nil, mapPgError(fmt.Errorf("get employee metrics: %w", err))
	}
	result := &domain.EmployeeMetricRows{
		Employees:   make([]domain.AssignmentMetrics, 0),
		Assignments: make([]domain.AssignmentMetrics, 0),
	}
	for _, row := range rows {
		if row.Overlapping {
			return nil, fmt.Errorf("%w: overlapping account assignments", domain.ErrValidation)
		}
		switch {
		case row.EmployeeID == 0:
			result.Total = row.AssignmentMetrics
		case row.AccountID == 0:
			result.Employees = append(result.Employees, row.AssignmentMetrics)
		default:
			result.Assignments = append(result.Assignments, row.AssignmentMetrics)
		}
	}
	if len(result.Employees) > maxEmployeeMetricRows || len(result.Assignments) > maxEmployeeMetricRows {
		return nil, fmt.Errorf("%w: at most %d employees or assignments per query", domain.ErrValidation, maxEmployeeMetricRows)
	}
	return result, nil
}
