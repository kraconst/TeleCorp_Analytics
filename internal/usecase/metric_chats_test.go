package usecase_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type metricChatsRepo struct {
	mockAccountDailyStatsRepo
	read func(context.Context, int64, domain.MetricChatQuery) ([]domain.MetricChat, error)
}

func (r *metricChatsRepo) GetMetricChats(ctx context.Context, id int64, q domain.MetricChatQuery) ([]domain.MetricChat, error) {
	return r.read(ctx, id, q)
}

func TestMetricChats_FormulaScopeAndCursor(t *testing.T) {
	ctx := domain.WithAuthClaims(t.Context(), domain.AuthClaims{UserID: 2, CompanyID: 71, Role: domain.RoleOwner})
	day := time.Date(2024, 3, 1, 1, 0, 0, 0, time.FixedZone("east", 3*3600))
	input := usecase.MetricPreviewInput{From: day, To: day, GroupBy: "employee",
		Filters: &domain.MetricFilters{AccountIDs: []int64{17}, EmployeeIDs: []int64{42, 43},
			Statuses: []string{"interested"}, TagIDs: []int64{11}, AlertTypes: []string{"complaint"}},
		Formula: &domain.MetricFormula{Op: domain.MetricAdd,
			Left:  &domain.MetricFormula{Metric: domain.MetricUnansweredChats},
			Right: &domain.MetricFormula{Metric: domain.MetricMessagesIn}}}
	calls := 0
	repo := &metricChatsRepo{read: func(ctx context.Context, id int64, q domain.MetricChatQuery) ([]domain.MetricChat, error) {
		calls++
		if _, ok := ctx.Deadline(); !ok || id != 71 || q.Limit != 51 || q.GroupBy != "employee" || q.GroupKey != "42" ||
			q.From != time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC) || q.To != q.From ||
			!slices.Equal(q.Filters.AccountIDs, input.Filters.AccountIDs) || !slices.Equal(q.Filters.EmployeeIDs, input.Filters.EmployeeIDs) ||
			!slices.Equal(q.Filters.TagIDs, input.Filters.TagIDs) || !slices.Equal(q.Filters.Statuses, input.Filters.Statuses) ||
			!slices.Equal(q.Filters.AlertTypes, input.Filters.AlertTypes) ||
			!q.Filters.IncludeCurrentOverdue || !slices.Equal(q.Metrics, []domain.MetricKey{domain.MetricMessagesIn, domain.MetricUnansweredChats}) {
			t.Fatalf("unexpected query for company %d: %+v", id, q)
		}
		if calls == 2 {
			if q.AfterID != 100 {
				t.Fatalf("after_id = %d", q.AfterID)
			}
			return []domain.MetricChat{{ChatID: 102}}, nil
		}
		if q.AfterID != 0 {
			t.Fatalf("initial cursor %d", q.AfterID)
		}
		rows := make([]domain.MetricChat, 51)
		for i := range rows {
			rows[i].ChatID = int64((i + 1) * 2)
		}
		return rows, nil
	}}
	uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
	first, err := uc.MetricChats(ctx, 71, input, "42", 0)
	if err != nil || len(first.Chats) != 50 || first.NextAfterID != 100 || first.Chats[49].ChatID != 100 || input.Filters.IncludeCurrentOverdue {
		t.Fatalf("first page: %+v, %v", first, err)
	}
	last, err := uc.MetricChats(ctx, 71, input, "42", first.NextAfterID)
	if err != nil || len(last.Chats) != 1 || last.Chats[0].ChatID != 102 || last.NextAfterID != 0 || calls != 2 {
		t.Fatalf("last page: %+v, %v", last, err)
	}
}

func TestMetricChats_GroupValidation(t *testing.T) {
	ctx := domain.WithAuthClaims(t.Context(), domain.AuthClaims{UserID: 2, CompanyID: 71, Role: domain.RoleOwner})
	day := time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		group, key string
		valid      bool
	}{
		{"none", "", true}, {"none", "2", false}, {"employee", "", true},
		{"employee", "0", false}, {"account", "+1", false}, {"account", "22", true},
		{"tag", "untagged", true}, {"tag", "3", true}, {"tag", "03", false},
		{"status", "new_lead", true}, {"status", "bad", false},
		{"alert_type", "custom", true}, {"alert_type", "urgent", true}, {"alert_type", "personal_chat", false},
		{"day", "2024-03-01", true}, {"day", "2024-02-29", false}, {"day", "2024-03-02", false},
		{"week", "2024-02-26", true}, {"week", "2024-03-01", false}, {"week", "2024-02-19", false}, {"week", "2024-03-04", false},
	} {
		t.Run(tc.group+"/"+tc.key, func(t *testing.T) {
			input := usecase.MetricPreviewInput{From: day, To: day, GroupBy: tc.group, Metric: domain.MetricAvgResponseTime}
			if tc.group == "alert_type" {
				input.Metric = domain.MetricAlertsCount
			}
			called := false
			repo := &metricChatsRepo{read: func(_ context.Context, _ int64, q domain.MetricChatQuery) ([]domain.MetricChat, error) {
				called = true
				if q.GroupBy != tc.group || q.GroupKey != tc.key {
					t.Fatalf("query: %+v", q)
				}
				return nil, nil
			}}
			got, err := usecase.NewAccountDailyStatsUsecase(repo, nil).MetricChats(ctx, 71, input, tc.key, 0)
			if tc.valid {
				if !called || err != nil || got.Chats == nil || len(got.Chats) != 0 {
					t.Fatalf("empty page: %+v, %v", got, err)
				}
			} else if called || !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("invalid group reached storage or wrong error: %v", err)
			}
		})
	}
}

func TestMetricChats_AccessAndErrors(t *testing.T) {
	ctx := domain.WithAuthClaims(t.Context(), domain.AuthClaims{UserID: 2, CompanyID: 71, Role: domain.RoleOwner})
	manager := domain.WithAuthClaims(t.Context(), domain.AuthClaims{UserID: 3, CompanyID: 71, Role: domain.RoleManager})
	day := time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC)
	input := usecase.MetricPreviewInput{From: day, To: day, Metric: domain.MetricAvgResponseTime}
	comparison := input
	comparison.ComparePrevious = true
	calls := 0
	repo := &metricChatsRepo{read: func(context.Context, int64, domain.MetricChatQuery) ([]domain.MetricChat, error) {
		calls++
		return nil, domain.ErrNotFound
	}}
	uc := usecase.NewAccountDailyStatsUsecase(repo, nil)
	for _, tc := range []struct {
		ctx       context.Context
		id, after int64
		input     usecase.MetricPreviewInput
		want      error
	}{
		{ctx, 72, 0, input, domain.ErrForbidden}, {manager, 71, 0, input, domain.ErrForbidden},
		{ctx, 0, 0, input, domain.ErrValidation}, {ctx, 71, -1, input, domain.ErrValidation},
		{ctx, 71, 0, comparison, domain.ErrValidation}, {ctx, 71, 0, usecase.MetricPreviewInput{}, domain.ErrValidation},
	} {
		if _, err := uc.MetricChats(tc.ctx, tc.id, tc.input, "", tc.after); !errors.Is(err, tc.want) || calls != 0 {
			t.Fatalf("want %v, got %v, calls=%d", tc.want, err, calls)
		}
	}
	if _, err := uc.MetricChats(ctx, 71, input, "", 0); !errors.Is(err, domain.ErrNotFound) || calls != 1 {
		t.Fatalf("repository error: %v, calls=%d", err, calls)
	}
}
