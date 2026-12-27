package usecase

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

const metricChatPageSize = 50

// MetricChats resolves a single displayed period, either its total or one series point.
func (u *AccountDailyStatsUsecase) MetricChats(ctx context.Context, companyID int64, input MetricPreviewInput, groupKey string, afterID int64) (*domain.MetricChatPage, error) {
	if err := input.validate(); err != nil {
		return nil, err
	}
	if companyID <= 0 || afterID < 0 {
		return nil, fmt.Errorf("%w: invalid company_id or after_id", domain.ErrValidation)
	}
	if input.ComparePrevious {
		return nil, fmt.Errorf("%w: specify a single period for metric chats", domain.ErrValidation)
	}
	if groupKey != "" && !input.validChatGroupKey(groupKey) {
		return nil, fmt.Errorf("%w: invalid group_key for %s", domain.ErrValidation, input.GroupBy)
	}
	if err := u.requireCompanyOwner(ctx, companyID); err != nil {
		return nil, err
	}
	keys := input.metricKeys()
	if len(keys) == 0 { // A constant formula has no source chats.
		return &domain.MetricChatPage{Chats: []domain.MetricChat{}}, nil
	}
	repo, ok := u.repo.(MetricChatsRepository)
	if !ok {
		return nil, errors.New("metric chats repository is not configured")
	}
	query := domain.MetricChatQuery{
		From: input.From, To: input.To, GroupBy: input.GroupBy, GroupKey: groupKey,
		Metrics: slices.Sorted(maps.Keys(keys)), AfterID: afterID, Limit: metricChatPageSize + 1,
	}
	if input.Filters != nil {
		query.Filters = *input.Filters
	}
	_, query.Filters.IncludeCurrentOverdue = keys[domain.MetricUnansweredChats]
	queryCtx, cancel := context.WithTimeout(ctx, metricPreviewTimeout)
	defer cancel()
	chats, err := repo.GetMetricChats(queryCtx, companyID, query)
	if err != nil {
		return nil, fmt.Errorf("get metric chats: %w", err)
	}
	page := &domain.MetricChatPage{Chats: chats}
	if chats == nil {
		page.Chats = []domain.MetricChat{}
	}
	if len(chats) > metricChatPageSize {
		page.Chats = chats[:metricChatPageSize]
		page.NextAfterID = chats[metricChatPageSize-1].ChatID
	}
	return page, nil
}

func (input MetricPreviewInput) validChatGroupKey(key string) bool {
	switch input.GroupBy {
	case "day", "week":
		start, err := time.Parse(time.DateOnly, key)
		if err != nil || start.After(input.To) {
			return false
		}
		if input.GroupBy == "week" {
			// A partial first week is still keyed by its Monday.
			return start.Weekday() == time.Monday && !start.AddDate(0, 0, 6).Before(input.From)
		}
		return !start.Before(input.From)
	case "status":
		return isValidChatStatus(domain.ChatStatus(key))
	case "alert_type":
		t := domain.AlertType(key)
		return t == domain.AlertTypeCustom || isValidAlertType(t)
	case "employee", "account", "tag":
		if input.GroupBy == "tag" && key == "untagged" {
			return true
		}
		id, err := strconv.ParseInt(key, 10, 64)
		return err == nil && id > 0 && strconv.FormatInt(id, 10) == key
	default:
		return false
	}
}
