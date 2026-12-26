package readtools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

var (
	managerTools = []string{ToolSearchChats, ToolSearchMessages, ToolGetChatDetails, ToolListAlerts}
	allTools     = append(slices.Clone(managerTools), ToolGetDashboardStats)
)

func toolNames(specs []domain.ToolSpec) []string {
	names := make([]string, 0, len(specs))
	for _, spec := range specs {
		names = append(names, spec.Name)
	}
	return names
}

func TestListDependsOnCaller(t *testing.T) {
	c := newWorld().catalog()
	brokenManager := domain.WithAuthClaims(context.Background(), domain.AuthClaims{UserID: 2, CompanyID: 1, Role: domain.RoleManager})
	for name, tc := range map[string]struct {
		ctx  context.Context
		want []string
	}{
		"owner":                    {ownerCtx(1), allTools},
		"manager":                  {managerCtx(1, 10), managerTools},
		"dev mode":                 {devCtx(), allTools},
		"no company":               {context.Background(), nil},
		"manager without employee": {brokenManager, nil},
	} {
		t.Run(name, func(t *testing.T) {
			specs := c.List(tc.ctx)
			if specs == nil || !slices.Equal(toolNames(specs), tc.want) {
				t.Fatalf("got %v, want %v", toolNames(specs), tc.want)
			}
		})
	}
}

func TestSchemasAreStrict(t *testing.T) {
	wantArgs := map[string][]string{
		ToolSearchChats:       {"from", "limit", "problematic", "query", "status", "tag", "to", "unanswered"},
		ToolSearchMessages:    {"from", "limit", "mode", "query", "to"},
		ToolGetChatDetails:    {"chat_id", "messages_limit"},
		ToolListAlerts:        {"resolved", "type"},
		ToolGetDashboardStats: {"from", "to"},
	}
	for _, spec := range newWorld().catalog().List(ownerCtx(1)) {
		var schema struct {
			Type                 string                     `json:"type"`
			Properties           map[string]json.RawMessage `json:"properties"`
			AdditionalProperties *bool                      `json:"additionalProperties"`
		}
		if err := json.Unmarshal(spec.InputSchema, &schema); err != nil {
			t.Fatalf("%s: %v", spec.Name, err)
		}
		names := make([]string, 0, len(schema.Properties))
		for name := range schema.Properties {
			names = append(names, name)
		}
		slices.Sort(names)
		if schema.Type != "object" || schema.AdditionalProperties == nil || *schema.AdditionalProperties ||
			!slices.Equal(names, wantArgs[spec.Name]) || spec.Description == "" {
			t.Errorf("%s: unexpected schema %s", spec.Name, spec.InputSchema)
		}
	}
}

// Критерий 2 RFC 10 на реальных usecase: владелец видит свою компанию, менеджер —
// только свои чаты, чужая компания не видна никому.
func TestToolsRespectAccess(t *testing.T) {
	for name, caller := range map[string]struct {
		ctx  context.Context
		want []int64
	}{
		"owner":         {ownerCtx(1), []int64{ownChat, foreignChat}},
		"manager":       {managerCtx(1, 10), []int64{ownChat}},
		"other company": {ownerCtx(2), []int64{otherChat}},
		"dev mode":      {devCtx(), []int64{ownChat, foreignChat}},
	} {
		for tool, args := range map[string]string{
			ToolSearchChats: ``, ToolSearchMessages: `{"query":"сообщение"}`, ToolListAlerts: `null`,
		} {
			t.Run(name+"/"+tool, func(t *testing.T) {
				result := mustCall(t, newWorld().catalog(), caller.ctx, tool, args)
				if got := chatIDs(result); !slices.Equal(got, caller.want) {
					t.Fatalf("got chats %v, want %v", got, caller.want)
				}
				for _, id := range []int64{ownChat, foreignChat, otherChat} {
					if !slices.Contains(caller.want, id) && strings.Contains(string(result.Content), fmt.Sprint(id)) {
						t.Fatalf("content exposes chat %d: %s", id, result.Content)
					}
				}
			})
		}
		t.Run(name+"/"+ToolGetChatDetails, func(t *testing.T) {
			for _, id := range []int64{ownChat, foreignChat, otherChat} {
				w := newWorld()
				result, err := w.catalog().Call(caller.ctx, ToolGetChatDetails, json.RawMessage(fmt.Sprintf(`{"chat_id":%d}`, id)))
				if slices.Contains(caller.want, id) {
					if err != nil || !slices.Equal(chatIDs(result), []int64{id}) {
						t.Fatalf("chat %d: got %+v, %v", id, result, err)
					}
					continue
				}
				denied := errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrForbidden)
				if !denied || result.Content != nil || len(w.readLog) != 0 {
					t.Fatalf("chat %d must be denied, got %+v, %v", id, result, err)
				}
			}
		})
	}
}

type dashboardSpy struct{ calls int }

func (s *dashboardSpy) GetDashboard(context.Context, int64, time.Time, time.Time) (*domain.DashboardStats, error) {
	s.calls++
	return &domain.DashboardStats{}, nil
}

func TestDashboardIsOwnerOnly(t *testing.T) {
	w := newWorld()
	if _, err := w.catalog().Call(managerCtx(1, 10), ToolGetDashboardStats, nil); !errors.Is(err, domain.ErrForbidden) || w.dashboardRuns != 0 {
		t.Fatalf("manager must be denied, got %v", err)
	}
	// Роль проверяет сам каталог: у этой зависимости проверки нет.
	spy := &dashboardSpy{}
	_, err := NewCatalog(Dependencies{Dashboard: spy}).Call(managerCtx(1, 10), ToolGetDashboardStats, nil)
	if !errors.Is(err, domain.ErrForbidden) || spy.calls != 0 {
		t.Fatalf("expected denial before the usecase, got %v after %d calls", err, spy.calls)
	}
}

func TestDashboardStats(t *testing.T) {
	type dashboard struct {
		From       string `json:"from"`
		To         string `json:"to"`
		MessagesIn int    `json:"messages_in"`
		AvgSeconds int64  `json:"avg_response_time_seconds"`
	}
	w := newWorld()
	c := w.catalog()
	for name, ctx := range map[string]context.Context{"owner": ownerCtx(1), "dev mode": devCtx()} {
		got := decodeContent[dashboard](t, mustCall(t, c, ctx, ToolGetDashboardStats, `{"from":"2026-03-01","to":"2026-03-31T23:00:00-03:00"}`))
		if got != (dashboard{From: "2026-03-01", To: "2026-04-01", MessagesIn: 100, AvgSeconds: 5400}) {
			t.Fatalf("%s: unexpected dashboard %+v", name, got)
		}
	}
	if got := decodeContent[dashboard](t, mustCall(t, c, ownerCtx(2), ToolGetDashboardStats, `{}`)); got.MessagesIn != 200 {
		t.Fatalf("dashboard must use the caller's company, got %+v", got)
	}

	c.now = func() time.Time { return baseTime }
	got := decodeContent[dashboard](t, mustCall(t, c, ownerCtx(1), ToolGetDashboardStats, ``))
	if got.From != "2026-02-09" || got.To != "2026-03-10" ||
		w.dashboardFrom.Format(dateLayout) != got.From || w.dashboardTo.Format(dateLayout) != got.To {
		t.Fatalf("unexpected default period %+v", got)
	}
	got = decodeContent[dashboard](t, mustCall(t, c, ownerCtx(1), ToolGetDashboardStats, `{"to":"2024-03-01"}`))
	if got.From != "2024-02-01" || got.To != "2024-03-01" {
		t.Fatalf("unexpected leap year period %+v", got)
	}
	if _, err := c.Call(ownerCtx(1), ToolGetDashboardStats, json.RawMessage(`{"from":"2026-03-11"}`)); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("future start must be rejected, got %v", err)
	}
}

func TestCallWithoutCompanyOrTool(t *testing.T) {
	c := newWorld().catalog()
	for _, name := range append(slices.Clone(allTools), "unknown") {
		if _, err := c.Call(context.Background(), name, nil); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("%s without a company: got %v", name, err)
		}
	}
	if _, err := c.Call(ownerCtx(1), "delete_chat", nil); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("unknown tool: got %v", err)
	}
	// Область dev-режима не подменяет компанию из claims.
	ctx := domain.WithCompanyScope(ownerCtx(1), 2)
	if got := chatIDs(mustCall(t, c, ctx, ToolSearchChats, ``)); !slices.Equal(got, []int64{ownChat, foreignChat}) {
		t.Errorf("claims company must win, got %v", got)
	}
}

func TestMissingDependencies(t *testing.T) {
	var typedNil *usecase.ChatUsecase
	c := NewCatalog(Dependencies{Chats: typedNil})
	if specs := c.List(ownerCtx(1)); specs == nil || len(specs) != 0 {
		t.Fatalf("expected an empty list, got %v", specs)
	}
	for _, name := range allTools {
		if _, err := c.Call(ownerCtx(1), name, nil); !errors.Is(err, domain.ErrUnavailable) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestInvalidArguments(t *testing.T) {
	for _, tc := range []struct{ tool, args, text string }{
		{ToolSearchChats, `{"company_id":2}`, `unknown argument "company_id"`},
		{ToolSearchChats, `{"employee_id":20}`, `unknown argument "employee_id"`},
		{ToolSearchChats, `{"Limit":5}`, `unknown argument "Limit"`},
		{ToolSearchChats, `{"limit":5} {}`, "single valid JSON object"},
		{ToolSearchChats, `[]`, "single valid JSON object"},
		{ToolSearchChats, `{"limit":`, "single valid JSON object"},
		{ToolSearchChats, `{"limit":"5"}`, `"limit" must be of type integer`},
		{ToolSearchChats, `{"limit":1.5}`, `"limit" must be of type integer`},
		{ToolSearchChats, `{"limit":0}`, "between 1 and 20"},
		{ToolSearchChats, `{"limit":21}`, "between 1 and 20"},
		{ToolSearchChats, `{"unanswered":"yes"}`, `"unanswered" must be of type boolean`},
		{ToolSearchChats, `{"status":"angry"}`, "must be one of: new_lead"},
		{ToolSearchChats, `{"tag":"a,b"}`, "single tag slug"},
		{ToolSearchChats, `{"tag":" "}`, "single tag slug"},
		{ToolSearchChats, `{"query":"a\u0000b"}`, "NUL"},
		{ToolSearchChats, `{"query":"` + strings.Repeat("я", 201) + `"}`, "at most 200"},
		{ToolSearchChats, `{"from":"10.03.2026"}`, "YYYY-MM-DD or RFC3339"},
		{ToolSearchChats, `{"to":""}`, "YYYY-MM-DD or RFC3339"},
		{ToolSearchChats, `{"from":"0001-01-01"}`, "supported date range"},
		{ToolSearchChats, `{"from":"2026-03-11","to":"2026-03-10"}`, "must not be after"},
		{ToolSearchChats, `{"from":"2026-03-10T15:00:00Z","to":"2026-03-10T10:00:00Z"}`, "must not be after"},
		{ToolSearchMessages, `{}`, `"query" is required`},
		{ToolSearchMessages, `{"query":null}`, `"query" is required`},
		{ToolSearchMessages, `{"query":"  "}`, "query is required"},
		{ToolSearchMessages, `{"query":"x","mode":"postgres"}`, "must be one of: auto"},
		{ToolSearchMessages, `{"query":"x","limit":50}`, "between 1 and 20"},
		{ToolSearchMessages, `{"query":"x","chat_id":102}`, "unknown argument"},
		{ToolGetChatDetails, ``, `"chat_id" is required`},
		{ToolGetChatDetails, `{"chat_id":-1}`, "must be positive"},
		{ToolGetChatDetails, `{"chat_id":101,"messages_limit":51}`, "between 1 and 50"},
		{ToolListAlerts, `{"resolved":true}`, `"resolved" must be of type string`},
		{ToolListAlerts, `{"resolved":"open"}`, "must be one of: false, true, all"},
		{ToolListAlerts, `{"type":"spam"}`, "must be one of: no_reply"},
		{ToolGetDashboardStats, `{"from":"2026-03-11","to":"2026-03-10"}`, "must not be after"},
		{ToolGetDashboardStats, `{"limit":1}`, "unknown argument"},
	} {
		t.Run(tc.tool+" "+clip(tc.args, 50), func(t *testing.T) {
			w := newWorld()
			result, err := w.catalog().Call(ownerCtx(1), tc.tool, json.RawMessage(tc.args))
			if !errors.Is(err, domain.ErrValidation) || !strings.Contains(err.Error(), tc.text) || result.Content != nil {
				t.Fatalf("expected validation error with %q, got %v", tc.text, err)
			}
			if len(w.readLog)+len(w.searchLog)+w.dashboardRuns != 0 || w.lastFilter.CompanyID != 0 {
				t.Fatal("data must not be read")
			}
		})
	}
}
