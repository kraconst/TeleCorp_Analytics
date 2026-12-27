package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/kraconst/GO_server/internal/domain"
)

func (s *AccountDailyStatsStorage) ListMetricWatches(ctx context.Context, afterID int64, limit int) ([]domain.MetricWatch, error) {
	if _, ok := domain.AuthClaimsFrom(ctx); ok {
		return nil, domain.ErrForbidden
	}
	if limit < 1 || afterID < 0 {
		return nil, domain.ErrValidation
	}
	const query = `SELECT w.id, w.company_id, w.title, w.chart_type, w.position, w.query_config AS config,
  w.created_at, w.updated_at, c.timezone
  FROM metric_widgets w JOIN companies c ON c.id = w.company_id
  WHERE w.id > $1 AND w.query_config #>> '{threshold,notify}' = 'true'
  ORDER BY w.id LIMIT $2`
	var rows []struct {
		metricWidgetRow
		Timezone string `db:"timezone"`
	}
	if err := s.db.SelectContext(ctx, &rows, query, afterID, limit); err != nil {
		return nil, mapPgError(fmt.Errorf("list metric watches: %w", err))
	}
	watches := make([]domain.MetricWatch, 0, len(rows))
	for i := range rows {
		w, err := rows[i].widget()
		if err != nil {
			return nil, err
		}
		watches = append(watches, domain.MetricWatch{Widget: *w, Timezone: rows[i].Timezone})
	}
	return watches, nil
}

func resolveMetricNotification(ctx context.Context, tx *sqlx.Tx, companyID, widgetID int64, at *time.Time) error {
	const query = `UPDATE metric_notifications SET resolved_at = GREATEST(created_at, COALESCE($3, clock_timestamp()))
  WHERE company_id = $1 AND widget_id = $2 AND resolved_at IS NULL`
	if _, err := tx.ExecContext(ctx, query, companyID, widgetID, at); err != nil {
		return mapPgError(fmt.Errorf("resolve metric notification: %w", err))
	}
	return nil
}

func (s *AccountDailyStatsStorage) RecordMetricCheck(ctx context.Context, watch domain.MetricWatch, checkedAt time.Time, n *domain.MetricNotification) (bool, error) {
	if _, ok := domain.AuthClaimsFrom(ctx); ok {
		return false, domain.ErrForbidden
	}
	w := watch.Widget
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin metric check: %w", err)
	}
	defer tx.Rollback()
	// UPDATE locks the widget and rechecks the predicate after any concurrent
	// writer commits. A stale evaluation cannot resolve a more recent breach.
	const claim = `UPDATE metric_widgets SET checked_at = $4
  WHERE company_id = $1 AND id = $2 AND updated_at = $3
    AND query_config #>> '{threshold,notify}' = 'true'
    AND (checked_at IS NULL OR checked_at < $4)`
	result, err := tx.ExecContext(ctx, claim, w.CompanyID, w.ID, w.UpdatedAt, checkedAt)
	if err != nil {
		return false, mapPgError(fmt.Errorf("claim metric check: %w", err))
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count claimed metric checks: %w", err)
	}
	if count == 0 {
		return false, nil
	}
	created := false
	if n == nil {
		if err := resolveMetricNotification(ctx, tx, w.CompanyID, w.ID, &checkedAt); err != nil {
			return false, err
		}
	} else {
		const insert = `INSERT INTO metric_notifications
    (company_id, widget_id, title, day, unit, op, threshold, value, sample_size, created_at)
    VALUES ($1,$2,$3,$4::date,$5,$6,$7,$8,$9,$10)
    ON CONFLICT (company_id, widget_id) WHERE resolved_at IS NULL DO NOTHING`
		result, err := tx.ExecContext(ctx, insert, w.CompanyID, w.ID, w.Title, n.Day, n.Unit, n.Op, n.Threshold, n.Value, n.SampleSize, checkedAt)
		if err != nil {
			return false, mapPgError(fmt.Errorf("create metric notification: %w", err))
		}
		count, err := result.RowsAffected()
		if err != nil {
			return false, fmt.Errorf("count metric notifications created: %w", err)
		}
		created = count == 1
	}
	if err := tx.Commit(); err != nil {
		return false, mapPgError(fmt.Errorf("commit metric check: %w", err))
	}
	return created, nil
}

func requireMetricReader(ctx context.Context, companyID, userID int64) error {
	if err := requireOwnerScope(ctx, companyID); err != nil {
		return err
	}
	claims, ok := domain.AuthClaimsFrom(ctx)
	if claims.UserID != userID || (ok && userID <= 0) {
		return domain.ErrForbidden
	}
	return nil
}

func (s *AccountDailyStatsStorage) ListMetricNotifications(ctx context.Context, companyID, userID, beforeID int64, limit int) (*domain.MetricNotificationPage, error) {
	if err := requireMetricReader(ctx, companyID, userID); err != nil {
		return nil, err
	}
	if limit < 1 || beforeID < 0 {
		return nil, domain.ErrValidation
	}
	// The unread badge and the page must refer to the same snapshot.
	tx, err := s.db.BeginTxx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin notification page: %w", err)
	}
	defer tx.Rollback()
	page := &domain.MetricNotificationPage{Items: make([]domain.MetricNotification, 0)}
	const scoped = ` FROM metric_notifications n LEFT JOIN metric_notification_reads r
  ON r.company_id = n.company_id AND r.notification_id = n.id
   AND r.user_id IS NOT DISTINCT FROM NULLIF($2::bigint,0)
  WHERE n.company_id = $1`
	if err := tx.GetContext(ctx, &page.Unread, `SELECT count(*)`+scoped+` AND r.notification_id IS NULL`, companyID, userID); err != nil {
		return nil, mapPgError(fmt.Errorf("count unread metric notifications: %w", err))
	}
	const list = `SELECT n.id, n.widget_id, n.title, to_char(n.day,'YYYY-MM-DD') AS day,
  n.unit, n.op, n.threshold, n.value, n.sample_size, n.created_at, n.resolved_at,
  r.notification_id IS NOT NULL AS read` + scoped + `
  AND ($3::bigint = 0 OR n.id < $3) ORDER BY n.id DESC LIMIT $4`
	if err := tx.SelectContext(ctx, &page.Items, list, companyID, userID, beforeID, limit+1); err != nil {
		return nil, mapPgError(fmt.Errorf("list metric notifications: %w", err))
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		page.NextBeforeID = page.Items[limit-1].ID
	}
	if err := tx.Commit(); err != nil {
		return nil, mapPgError(fmt.Errorf("commit notification page: %w", err))
	}
	return page, nil
}

func (s *AccountDailyStatsStorage) MarkMetricNotificationsRead(ctx context.Context, companyID, userID, throughID int64) error {
	if err := requireMetricReader(ctx, companyID, userID); err != nil {
		return err
	}
	if throughID < 1 {
		return domain.ErrValidation
	}
	const query = `INSERT INTO metric_notification_reads (company_id, notification_id, user_id)
  SELECT company_id, id, NULLIF($2::bigint,0) FROM metric_notifications
  WHERE company_id = $1 AND id <= $3 ORDER BY id
  ON CONFLICT (notification_id, user_id) DO NOTHING`
	if _, err := s.db.ExecContext(ctx, query, companyID, userID, throughID); err != nil {
		return mapPgError(fmt.Errorf("mark metric notifications read: %w", err))
	}
	return nil
}
