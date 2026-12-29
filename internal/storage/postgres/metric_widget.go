package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/kraconst/GO_server/internal/domain"
)

const metricWidgetColumns = `id, company_id, title, chart_type, position, query_config AS config, created_at, updated_at`

type metricWidgetRow struct {
	domain.MetricWidget
	Config []byte `db:"config"`
}

func (row *metricWidgetRow) widget() (*domain.MetricWidget, error) {
	decoder := json.NewDecoder(bytes.NewReader(row.Config))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&row.Query); err != nil {
		return nil, fmt.Errorf("decode metric widget %d: %w", row.ID, err)
	}
	return &row.MetricWidget, nil
}

func (s *AccountDailyStatsStorage) ListMetricWidgets(ctx context.Context, companyID int64) ([]domain.MetricWidget, error) {
	if err := requireOwnerScope(ctx, companyID); err != nil {
		return nil, err
	}
	var rows []metricWidgetRow
	const query = `SELECT ` + metricWidgetColumns + ` FROM metric_widgets WHERE company_id = $1 ORDER BY position, id`
	if err := s.db.SelectContext(ctx, &rows, query, companyID); err != nil {
		return nil, mapPgError(fmt.Errorf("list metric widgets: %w", err))
	}
	widgets := make([]domain.MetricWidget, 0, len(rows))
	for i := range rows {
		w, err := rows[i].widget()
		if err != nil {
			return nil, err
		}
		widgets = append(widgets, *w)
	}
	return widgets, nil
}

func (s *AccountDailyStatsStorage) CreateMetricWidget(ctx context.Context, w domain.MetricWidget) (*domain.MetricWidget, error) {
	if err := requireOwnerScope(ctx, w.CompanyID); err != nil {
		return nil, err
	}
	config, err := json.Marshal(w.Query)
	if err != nil {
		return nil, fmt.Errorf("encode metric widget: %w", err)
	}
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin create metric widget: %w", err)
	}
	defer tx.Rollback()
	// A separate statement after the company lock sees the previous writer's
	// committed insert under PostgreSQL's default read-committed isolation.
	var lockedID int64
	if err := tx.GetContext(ctx, &lockedID, `SELECT id FROM companies WHERE id = $1 FOR NO KEY UPDATE`, w.CompanyID); err != nil {
		return nil, mapPgError(fmt.Errorf("lock company for metric widget: %w", err))
	}
	var count int
	if err := tx.GetContext(ctx, &count, `SELECT COUNT(*) FROM metric_widgets WHERE company_id = $1`, w.CompanyID); err != nil {
		return nil, mapPgError(fmt.Errorf("count metric widgets: %w", err))
	}
	if count >= domain.MaxMetricWidgets {
		return nil, fmt.Errorf("%w: metric widget limit reached", domain.ErrValidation)
	}
	const query = `INSERT INTO metric_widgets (company_id, title, chart_type, position, query_config)
		VALUES ($1, $2, $3, $4, $5::jsonb) RETURNING ` + metricWidgetColumns
	var row metricWidgetRow
	if err := tx.GetContext(ctx, &row, query, w.CompanyID, w.Title, w.ChartType, w.Position, config); err != nil {
		return nil, mapPgError(fmt.Errorf("create metric widget: %w", err))
	}
	created, err := row.widget()
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, mapPgError(fmt.Errorf("commit metric widget: %w", err))
	}
	return created, nil
}

func (s *AccountDailyStatsStorage) UpdateMetricWidget(ctx context.Context, companyID, id int64, patch domain.MetricWidgetPatch) (*domain.MetricWidget, error) {
	if err := requireOwnerScope(ctx, companyID); err != nil {
		return nil, err
	}
	if patch.Title == nil && patch.ChartType == nil && patch.Position == nil && patch.Query == nil {
		return nil, fmt.Errorf("%w: at least one widget field is required", domain.ErrValidation)
	}
	var config []byte
	if patch.Query != nil {
		data, err := json.Marshal(patch.Query)
		if err != nil {
			return nil, fmt.Errorf("encode metric widget patch: %w", err)
		}
		config = data
	}
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin metric widget update: %w", err)
	}
	defer tx.Rollback()
	if patch.Query != nil {
		var changed bool
		// The worker always checks today's total without comparison. Grouping
		// still matters because employee attribution can change that total.
		// Only filters contain arrays. Mutual JSONB containment compares those
		// as sets while preserving formula operands and threshold values.
		const lock = `SELECT NOT (prev @> next AND next @> prev)
			FROM metric_widgets w
			CROSS JOIN LATERAL (
				SELECT '{"group_by":"none","filters":{}}'::jsonb AS defaults,
				       '{from,to,compare_previous}'::text[] AS ignored
			) opts
			CROSS JOIN LATERAL (
				SELECT (defaults || w.query_config) - ignored AS prev,
				       (defaults || $3::jsonb) - ignored AS next
			) normalized
			WHERE w.company_id = $1 AND w.id = $2 FOR UPDATE OF w`
		if err := tx.GetContext(ctx, &changed, lock, companyID, id, config); err != nil {
			return nil, mapPgError(fmt.Errorf("lock metric widget: %w", err))
		}
		if changed {
			if err := resolveMetricNotification(ctx, tx, companyID, id, nil); err != nil {
				return nil, err
			}
		}
	}
	const query = `UPDATE metric_widgets
		SET title = COALESCE($3, title), chart_type = COALESCE($4, chart_type),
		    position = COALESCE($5, position), query_config = COALESCE($6::jsonb, query_config),
		    updated_at = GREATEST(clock_timestamp(), updated_at + interval '1 microsecond')
		WHERE company_id = $1 AND id = $2 RETURNING ` + metricWidgetColumns
	var row metricWidgetRow
	if err := tx.GetContext(ctx, &row, query, companyID, id, patch.Title, patch.ChartType, patch.Position, config); err != nil {
		return nil, mapPgError(fmt.Errorf("update metric widget: %w", err))
	}
	updated, err := row.widget()
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, mapPgError(fmt.Errorf("commit metric widget update: %w", err))
	}
	return updated, nil
}

func (s *AccountDailyStatsStorage) DeleteMetricWidget(ctx context.Context, companyID, id int64) error {
	if err := requireOwnerScope(ctx, companyID); err != nil {
		return err
	}
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin metric widget deletion: %w", err)
	}
	defer tx.Rollback()
	var deletedID int64
	const query = `DELETE FROM metric_widgets WHERE company_id = $1 AND id = $2 RETURNING id`
	if err := tx.GetContext(ctx, &deletedID, query, companyID, id); err != nil {
		return mapPgError(fmt.Errorf("delete metric widget: %w", err))
	}
	if err := resolveMetricNotification(ctx, tx, companyID, id, nil); err != nil {
		return err
	}
	return mapPgError(tx.Commit())
}
