package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

// Match the unfiltered dashboard, including historical imports for which only
// daily aggregates remain. Keep the weighted average in ns until conversion.
const dashboardHistorySQL = effectiveAccountDailyStatsCTE + `
 SELECT to_char(s.day::timestamp, 'YYYY-MM-DD') AS day_key,
        SUM(s.messages_in) AS messages_in, SUM(s.messages_out) AS messages_out,
        SUM(s.active_chats) AS active_chats, SUM(s.new_contacts) AS new_contacts,
        SUM(s.response_count) AS response_count,
        ` + weightedResponseTimeSQL + ` AS average_ns
 FROM effective_account_daily_stats s
 GROUP BY s.day ORDER BY s.day`

// A day is a separate evaluation period. For non-alert metrics, the alert
// filter must match on that day, not just somewhere in the full date range.
// Apply it after response clocks and first contacts have been determined.
const eventHistorySQL = metricEligibleEventsSQL + `
 SELECT to_char(e.day::timestamp, 'YYYY-MM-DD') AS day_key,
        COUNT(*) FILTER (WHERE e.kind = 'in') AS messages_in,
        COUNT(*) FILTER (WHERE e.kind = 'out') AS messages_out,
        COUNT(DISTINCT e.chat_id) FILTER (WHERE e.kind IN ('in','out')) AS active_chats,
        COUNT(*) FILTER (WHERE e.kind = 'contact') AS new_contacts,
        COUNT(e.duration) AS response_count,
        COALESCE(AVG(EXTRACT(EPOCH FROM e.duration)), 0)::float8 AS avg_response_seconds,
        COALESCE(MAX(EXTRACT(EPOCH FROM e.duration)), 0)::float8 AS max_response_seconds,
        COUNT(*) FILTER (WHERE e.kind = 'alert') AS alerts_count
 FROM eligible e CROSS JOIN bounds b
 WHERE $11 OR COALESCE(cardinality($10), 0) = 0 OR EXISTS (
    SELECT 1 FROM alerts a
    WHERE a.company_id = b.id AND a.chat_id = e.chat_id
      AND a.type <> 'personal_chat' AND a.type = ANY($10)
      AND a.created_at >= e.day::timestamp AT TIME ZONE b.timezone
      AND a.created_at < (e.day + 1)::timestamp AT TIME ZONE b.timezone
 )
 GROUP BY e.day ORDER BY e.day`

// GetMetricHistory returns sparse daily totals. Grouping affects eligibility
// (employee requires an assignment), but thresholds always apply to the total.
func (s *AccountDailyStatsStorage) GetMetricHistory(ctx context.Context, companyID int64, from, to time.Time, groupBy string, filters domain.MetricFilters, alerts bool) (map[string]domain.AssignmentMetrics, error) {
	var rows []struct {
		domain.AssignmentMetrics
		Day       string        `db:"day_key"`
		AverageNS time.Duration `db:"average_ns"`
	}
	start, end := from.Format(time.DateOnly), to.Format(time.DateOnly)
	dashboard := groupBy == "none" && !alerts && !filters.IncludeMaxResponse && len(filters.AccountIDs) == 0 && len(filters.EmployeeIDs) == 0 &&
		len(filters.Statuses) == 0 && len(filters.TagIDs) == 0 && len(filters.AlertTypes) == 0
	var err error
	if dashboard {
		err = s.db.SelectContext(ctx, &rows, dashboardHistorySQL, companyID, start, end, nil)
	} else {
		err = s.db.SelectContext(ctx, &rows, eventHistorySQL, companyID, start, end, filters.AccountIDs,
			filters.EmployeeIDs, groupBy, false, filters.Statuses, filters.TagIDs, filters.AlertTypes, alerts, "", false)
	}
	if err != nil {
		return nil, mapPgError(fmt.Errorf("get metric history: %w", err))
	}
	result := make(map[string]domain.AssignmentMetrics, len(rows))
	for _, row := range rows {
		if dashboard {
			row.AvgResponseSeconds = row.AverageNS.Seconds()
		}
		result[row.Day] = row.AssignmentMetrics
	}
	return result, nil
}
