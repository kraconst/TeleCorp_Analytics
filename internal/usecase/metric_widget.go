package usecase

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
)

func (u *AccountDailyStatsUsecase) widgetRepo(ctx context.Context, companyID int64) (MetricWidgetRepository, error) {
	if companyID <= 0 {
		return nil, fmt.Errorf("%w: company_id must be positive", domain.ErrValidation)
	}
	if err := u.requireCompanyOwner(ctx, companyID); err != nil {
		return nil, err
	}
	repo, ok := u.repo.(MetricWidgetRepository)
	if !ok {
		return nil, errors.New("metric widget repository is not configured")
	}
	return repo, nil
}

func (u *AccountDailyStatsUsecase) ListMetricWidgets(ctx context.Context, companyID int64) ([]domain.MetricWidget, error) {
	repo, err := u.widgetRepo(ctx, companyID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, metricPreviewTimeout)
	defer cancel()
	widgets, err := repo.ListMetricWidgets(ctx, companyID)
	if err != nil {
		return nil, err
	}
	if widgets == nil {
		widgets = []domain.MetricWidget{}
	}
	return widgets, nil
}

func (u *AccountDailyStatsUsecase) CreateMetricWidget(ctx context.Context, w domain.MetricWidget) (*domain.MetricWidget, error) {
	repo, err := u.widgetRepo(ctx, w.CompanyID)
	if err != nil {
		return nil, err
	}
	patch := domain.MetricWidgetPatch{Title: &w.Title, ChartType: &w.ChartType, Position: &w.Position, Query: &w.Query}
	if err := normalizeWidgetPatch(&patch); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, metricPreviewTimeout)
	defer cancel()
	return repo.CreateMetricWidget(ctx, domain.MetricWidget{
		CompanyID: w.CompanyID, Title: *patch.Title, ChartType: w.ChartType, Position: w.Position, Query: w.Query,
	})
}

func (u *AccountDailyStatsUsecase) UpdateMetricWidget(ctx context.Context, companyID, id int64, patch domain.MetricWidgetPatch) (*domain.MetricWidget, error) {
	repo, err := u.widgetRepo(ctx, companyID)
	if err != nil {
		return nil, err
	}
	if id <= 0 {
		return nil, fmt.Errorf("%w: widget id must be positive", domain.ErrValidation)
	}
	if err := normalizeWidgetPatch(&patch); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, metricPreviewTimeout)
	defer cancel()
	return repo.UpdateMetricWidget(ctx, companyID, id, patch)
}

func (u *AccountDailyStatsUsecase) DeleteMetricWidget(ctx context.Context, companyID, id int64) error {
	repo, err := u.widgetRepo(ctx, companyID)
	if err != nil {
		return err
	}
	if id <= 0 {
		return fmt.Errorf("%w: widget id must be positive", domain.ErrValidation)
	}
	ctx, cancel := context.WithTimeout(ctx, metricPreviewTimeout)
	defer cancel()
	return repo.DeleteMetricWidget(ctx, companyID, id)
}

func normalizeWidgetPatch(p *domain.MetricWidgetPatch) error {
	if p.Title == nil && p.ChartType == nil && p.Position == nil && p.Query == nil {
		return fmt.Errorf("%w: empty widget patch", domain.ErrValidation)
	}
	if p.Title != nil {
		title := strings.TrimSpace(*p.Title)
		if title == "" || utf8.RuneCountInString(title) > 120 || strings.ContainsRune(title, 0) {
			return fmt.Errorf("%w: title must contain 1 to 120 characters", domain.ErrValidation)
		}
		p.Title = &title
	}
	if p.ChartType != nil {
		switch *p.ChartType {
		case "kpi", "bar", "line", "table":
		default:
			return fmt.Errorf("%w: unsupported chart_type", domain.ErrValidation)
		}
	}
	if p.Position != nil && (*p.Position < 0 || *p.Position > math.MaxInt32) {
		return fmt.Errorf("%w: invalid widget position", domain.ErrValidation)
	}
	if q := p.Query; q != nil {
		from, err := time.Parse(time.DateOnly, q.From)
		if err != nil {
			return fmt.Errorf("%w: query.from must be YYYY-MM-DD", domain.ErrValidation)
		}
		to, err := time.Parse(time.DateOnly, q.To)
		if err != nil {
			return fmt.Errorf("%w: query.to must be YYYY-MM-DD", domain.ErrValidation)
		}
		input := MetricPreviewInput{From: from, To: to, GroupBy: q.GroupBy, Filters: q.Filters,
			Metric: q.Metric, Formula: q.Formula, Threshold: q.Threshold, ComparePrevious: q.ComparePrevious}
		return input.validate()
	}
	return nil
}
