package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

// Grouping uses the current chat classification. Determine first contacts and
// response times before filtering by the assignment at each event's timestamp.
// $11 selects the alerts stream. $12 is an optional group key for source chats.
// $13 adds the current working-chat population, including silent chats.
const metricEligibleEventsSQL = `
 WITH bounds AS (
    SELECT id, timezone, no_reply_threshold,
           $2::date::timestamp AT TIME ZONE timezone AS start_at,
           ($3::date + 1)::timestamp AT TIME ZONE timezone AS end_at
    FROM companies WHERE id = $1
 ), working AS MATERIALIZED (
    SELECT c.id, c.contact_id, c.status, a.id AS account_id,
           COALESCE(NULLIF(a.username, ''), a.phone) AS account_label,
           c.last_message_at, c.awaiting_reply_since, b.no_reply_threshold,
           b.timezone, b.start_at, b.end_at,
           ` + metricChatMatchesSQL + ` AS matches_filter
    FROM bounds b
    JOIN accounts a ON a.company_id = b.id
    JOIN chats c ON c.account_id = a.id
    JOIN contacts ct ON ct.id = c.contact_id AND ct.company_id = b.id
    WHERE NOT EXISTS (
        SELECT 1 FROM confirmed_personal_chats p WHERE p.company_id = b.id AND p.chat_id = c.id
    )
 ), first_contacts AS (
    SELECT DISTINCT ON (w.contact_id) w.id, COALESCE(m.sent_at, w.last_message_at) AS first_at
    FROM working w
    LEFT JOIN LATERAL (
        SELECT sent_at FROM messages WHERE chat_id = w.id ORDER BY sent_at LIMIT 1
    ) m ON true
    WHERE NOT $11::boolean
    ORDER BY w.contact_id, COALESCE(m.sent_at, w.last_message_at), w.id
 ), message_context AS (
    SELECT w.account_id, m.chat_id, m.telegram_message_id, m.direction, m.sent_at,
           (m.sent_at AT TIME ZONE w.timezone)::date AS day
    FROM working w JOIN messages m ON m.chat_id = w.id
    WHERE NOT $11 AND w.matches_filter
      AND m.sent_at >= (($2::date - 30)::timestamp AT TIME ZONE w.timezone)
      AND m.sent_at < w.end_at
      AND (COALESCE(cardinality($4::bigint[]), 0) = 0 OR w.account_id = ANY($4))
 ), ` + responseDurationsCTE + `, events AS (
    SELECT chat_id, sent_at, direction::text AS kind, duration, NULL::text AS alert_type
    FROM responses WHERE day BETWEEN $2::date AND $3::date
    UNION ALL
    SELECT f.id, f.first_at, 'contact', NULL, NULL
    FROM first_contacts f CROSS JOIN bounds b
    WHERE f.first_at >= b.start_at AND f.first_at < b.end_at
    UNION ALL
    SELECT id, NOW(), 'overdue', NULL, NULL
    FROM working
    WHERE $7::boolean AND $6::text IN ('status','account','tag','employee','none')
      AND NOW() - awaiting_reply_since > (no_reply_threshold / 1000000000.0) * INTERVAL '1 second'
    UNION ALL
    SELECT id, NOW(), 'chat', NULL, NULL
    FROM working
    WHERE $13::boolean AND $6::text IN ('status','account','tag','employee','none')
    UNION ALL
    SELECT a.chat_id, a.created_at, 'alert', NULL, a.type
    FROM alerts a JOIN bounds b ON a.company_id = b.id
    WHERE $11 AND a.type <> 'personal_chat'
      AND (COALESCE(cardinality($10), 0) = 0 OR a.type = ANY($10))
      AND a.created_at >= b.start_at AND a.created_at < b.end_at
 ), eligible AS (
    SELECT ev.chat_id, ev.kind, ev.duration, ev.alert_type,
           (ev.sent_at AT TIME ZONE w.timezone)::date AS day,
           w.status, w.account_id, w.account_label
    FROM events ev JOIN working w ON w.id = ev.chat_id
    WHERE w.matches_filter AND (COALESCE(cardinality($4), 0) = 0 OR w.account_id = ANY($4))
      AND (($6 <> 'employee' AND ` + metricUnfilteredSQL + `)
           OR EXISTS (
               SELECT 1 FROM account_assignments h
               JOIN employees emp ON emp.id = h.employee_id AND emp.company_id = $1
               WHERE h.account_id = w.account_id
                 AND ev.sent_at >= h.from_time AND (h.to_time IS NULL OR ev.sent_at < h.to_time)
                 AND (COALESCE(cardinality($5), 0) = 0 OR h.employee_id = ANY($5))
                 AND ($6 <> 'employee' OR $12::text = '' OR h.employee_id::text = $12)
           ))
 )`

const metricEventsSQL = metricEligibleEventsSQL + `, expanded AS (
    -- The total branch sees each event only once even with several active tags.
    SELECT day, chat_id, kind, duration, NULL::text AS group_key, NULL::text AS label FROM eligible
    UNION ALL
    SELECT e.day, e.chat_id, e.kind, e.duration,
           CASE $6
               WHEN 'day' THEN to_char(e.day::timestamp, 'YYYY-MM-DD')
               WHEN 'week' THEN to_char(date_trunc('week', e.day::timestamp), 'YYYY-MM-DD')
               WHEN 'account' THEN e.account_id::text
               WHEN 'status' THEN e.status::text
               WHEN 'tag' THEN COALESCE(tag.id::text, 'untagged')
               WHEN 'alert_type' THEN e.alert_type
           END,
           CASE $6 WHEN 'account' THEN e.account_label WHEN 'tag' THEN COALESCE(tag.name, 'Без тегов') END
    FROM eligible e
    LEFT JOIN (
        SELECT ct.chat_id, t.id, t.name FROM chat_tags ct
        JOIN tags t ON t.id = ct.tag_id AND t.company_id = $1
        WHERE ct.state = 'active' AND (COALESCE(cardinality($9), 0) = 0 OR t.id = ANY($9))
    ) tag ON $6 = 'tag' AND tag.chat_id = e.chat_id
    WHERE $6 NOT IN ('none', 'employee')
 )`

const metricGroupsSQL = metricEventsSQL + `, daily AS (
    SELECT group_key, MAX(label) AS label,
           COUNT(*) FILTER (WHERE kind = 'in') AS incoming,
           COUNT(*) FILTER (WHERE kind = 'out') AS outgoing,
           COUNT(DISTINCT chat_id) FILTER (WHERE kind IN ('in','out')) AS active_chats,
           COUNT(*) FILTER (WHERE kind = 'contact') AS new_contacts,
           COUNT(duration) AS responses, SUM(EXTRACT(EPOCH FROM duration)) AS response_seconds,
           MAX(EXTRACT(EPOCH FROM duration)) AS max_seconds,
           COUNT(*) FILTER (WHERE kind = 'chat') AS total_chats,
           COUNT(*) FILTER (WHERE kind = 'overdue') AS unanswered,
           COUNT(*) FILTER (WHERE kind = 'alert') AS alerts_count
    FROM expanded GROUP BY group_key, day
 )
 SELECT COALESCE(group_key, '') AS group_key, COALESCE(MAX(label), group_key, '') AS label,
        SUM(incoming) AS messages_in, SUM(outgoing) AS messages_out, MAX(active_chats) AS active_chats,
        SUM(new_contacts) AS new_contacts, SUM(responses) AS response_count,
        COALESCE(SUM(response_seconds) / NULLIF(SUM(responses), 0), 0)::float8 AS avg_response_seconds,
        COALESCE(MAX(max_seconds), 0)::float8 AS max_response_seconds,
        SUM(total_chats) AS total_chats,
        SUM(unanswered) AS unanswered_chats, SUM(alerts_count) AS alerts_count
 FROM daily GROUP BY group_key ORDER BY group_key LIMIT $14`

const maxMetricGroups = 200

func (s *AccountDailyStatsStorage) GetMetricGroups(ctx context.Context, companyID int64, from, to time.Time, groupBy string, filters domain.MetricFilters) (*domain.MetricGroups, error) {
	result := &domain.MetricGroups{Groups: []domain.MetricGroup{}}
	switch groupBy {
	case "day", "week":
		// Populate the calendar in civil dates, including empty and partial weeks.
		first := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.UTC)
		last := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, time.UTC)
		step := 1
		if groupBy == "week" {
			step = 7
			first = first.AddDate(0, 0, -(int(first.Weekday())+6)%7)
		}
		for date := first; !date.After(last); date = date.AddDate(0, 0, step) {
			if len(result.Groups) >= maxMetricGroups {
				return nil, fmt.Errorf("%w: at most %d groups", domain.ErrValidation, maxMetricGroups)
			}
			key := date.Format(time.DateOnly)
			result.Groups = append(result.Groups, domain.MetricGroup{Key: key, Label: key})
		}
	case "account", "status", "tag", "alert_type", "none":
	default:
		return nil, fmt.Errorf("%w: unknown metric grouping", domain.ErrValidation)
	}
	var rows []struct {
		domain.AssignmentMetrics
		Key   string `db:"group_key"`
		Label string `db:"label"`
	}
	// The dashboard lacks maxima and the current chat population. Those
	// ungrouped queries also reach this repository, but need working events.
	alerts := groupBy == "alert_type" || groupBy == "none" && !filters.IncludeMaxResponse && !filters.IncludeCurrentChats
	err := s.db.SelectContext(ctx, &rows, metricGroupsSQL, companyID, from.Format(time.DateOnly), to.Format(time.DateOnly),
		filters.AccountIDs, filters.EmployeeIDs, groupBy, filters.IncludeCurrentOverdue && !alerts,
		filters.Statuses, filters.TagIDs, filters.AlertTypes, alerts, "", filters.IncludeCurrentChats, maxMetricGroups+2)
	if err != nil {
		return nil, mapPgError(fmt.Errorf("get metric groups: %w", err))
	}
	calendarIndex := 0
	for _, row := range rows {
		if row.Key == "" {
			result.Total = row.AssignmentMetrics
			continue
		}
		if groupBy == "day" || groupBy == "week" {
			for calendarIndex < len(result.Groups) && result.Groups[calendarIndex].Key != row.Key {
				calendarIndex++
			}
			if calendarIndex == len(result.Groups) {
				return nil, fmt.Errorf("%w: invalid calendar group", domain.ErrValidation)
			}
			result.Groups[calendarIndex].Stats = row.AssignmentMetrics
			continue
		}
		if len(result.Groups) >= maxMetricGroups {
			return nil, fmt.Errorf("%w: at most %d groups", domain.ErrValidation, maxMetricGroups)
		}
		result.Groups = append(result.Groups, domain.MetricGroup{Key: row.Key, Label: row.Label, Stats: row.AssignmentMetrics})
	}
	return result, nil
}
