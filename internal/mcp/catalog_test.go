package mcp

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
	"github.com/kraconst/GO_server/internal/usecase/readtools"
)

var _ Catalog = (*readtools.Catalog)(nil)

// fakeData — зависимости настоящего каталога: чат 101 сначала принадлежит
// сотруднику 10, чат 102 всегда принадлежит сотруднику 20.
type fakeData struct {
	t          *testing.T
	owner101   *atomic.Int64
	private101 *atomic.Bool
}

func newFakeData(t *testing.T) fakeData {
	data := fakeData{t: t, owner101: new(atomic.Int64), private101: new(atomic.Bool)}
	data.owner101.Store(10)
	return data
}

func (d fakeData) catalog() *readtools.Catalog {
	return readtools.NewCatalog(readtools.Dependencies{Chats: d, Messages: d, Search: d, Alerts: d, Dashboard: d})
}

// visible применяет права из контекста так же, как usecase-слой.
func (d fakeData) visible(ctx context.Context, companyID, chatID int64) bool {
	d.t.Helper()
	if source, _ := domain.AccessSourceFrom(ctx); source != domain.AccessSourceMCP {
		d.t.Errorf("access source = %q", source)
	}
	employee, err := domain.ManagerEmployee(ctx, companyID)
	owners := map[int64]int64{101: d.owner101.Load(), 102: 20}
	return err == nil && companyID == 1 && owners[chatID] != 0 && (employee == nil || *employee == owners[chatID])
}

func (d fakeData) ListByFilter(ctx context.Context, f domain.ChatFilter) ([]domain.Chat, error) {
	var chats []domain.Chat
	for _, id := range []int64{101, 102} {
		if d.visible(ctx, f.CompanyID, id) {
			chats = append(chats, domain.Chat{ID: id})
		}
	}
	return chats, nil
}

func (d fakeData) GetDetails(ctx context.Context, companyID, id int64) (*usecase.ChatDetails, error) {
	if !d.visible(ctx, companyID, id) {
		return nil, domain.ErrNotFound
	}
	data := &usecase.ChatDetails{Chat: domain.Chat{ID: id, Status: domain.ChatStatusUnhappy}, Contact: &domain.Contact{Name: "Анна"}}
	if id == 101 && d.private101.Load() {
		data.Contact.Name = "W3-PRIVATE"
		data.Tags = []domain.Tag{{Slug: domain.PersonalChatTagSlug, Source: domain.TagSourceManual, State: domain.TagStateActive}}
	}
	return data, nil
}

func (d fakeData) ListRecentByChat(ctx context.Context, companyID, chatID int64, _ int) ([]domain.Message, error) {
	if chatID == 101 && d.private101.Load() {
		d.t.Error("attempted to load personal history")
	}
	if !d.visible(ctx, companyID, chatID) {
		return nil, domain.ErrNotFound
	}
	return []domain.Message{{ID: 1, ChatID: chatID, Direction: domain.MessageDirectionIn, Text: "где мой заказ"}}, nil
}

func (d fakeData) Search(ctx context.Context, companyID int64, _ domain.MessageSearchQuery) (domain.MessageSearchResult, error) {
	var items []domain.MessageSearchItem
	for _, id := range []int64{101, 102} {
		if d.visible(ctx, companyID, id) {
			items = append(items, domain.MessageSearchItem{ChatID: id, MessageID: id, Snippet: "где мой заказ"})
		}
	}
	return domain.MessageSearchResult{Items: items, ModeUsed: domain.SearchModeFulltext}, nil
}

func (d fakeData) ListByCompany(ctx context.Context, companyID int64, _ domain.AlertFilter) ([]domain.Alert, error) {
	var alerts []domain.Alert
	for _, id := range []int64{101, 102} {
		if d.visible(ctx, companyID, id) {
			alerts = append(alerts, domain.Alert{ID: id, CompanyID: companyID, ChatID: id, Type: domain.AlertTypeComplaint})
		}
	}
	return alerts, nil
}

func (d fakeData) GetDashboard(context.Context, int64, time.Time, time.Time) (*domain.DashboardStats, error) {
	return &domain.DashboardStats{MessagesIn: 42}, nil
}

func TestPersonalChatHiddenOnConnectedMCPClient(t *testing.T) {
	for _, claims := range []domain.AuthClaims{ownerClaims(1), managerClaims(2, 10)} {
		data := newFakeData(t)
		session := connect(t, newServer(t, data.catalog(), 0, as(claims)), "")
		id := map[string]any{"chat_id": 101}
		if _, denied := callTool(t, session, readtools.ToolGetChatDetails, id); denied {
			t.Fatal("working chat should be available")
		}
		// Simulate stale list, alert and index candidates on an already opened connection.
		data.private101.Store(true)
		for _, call := range []struct {
			tool string
			args map[string]any
		}{
			{readtools.ToolGetChatDetails, id},
			{readtools.ToolSearchChats, nil},
			{readtools.ToolSearchMessages, map[string]any{"query": "заказ"}},
			{readtools.ToolListAlerts, nil},
		} {
			text, denied := callTool(t, session, call.tool, call.args)
			if denied != (call.tool == readtools.ToolGetChatDetails) ||
				strings.Contains(text, "101") || strings.Contains(text, "W3-PRIVATE") {
				t.Fatalf("%s exposed a personal chat or failed unexpectedly: %s", call.tool, text)
			}
			if !denied && claims.Role == domain.RoleOwner && !strings.Contains(text, "102") {
				t.Fatalf("%s lost the working chat: %s", call.tool, text)
			}
		}
		data.private101.Store(false)
		if _, denied := callTool(t, session, readtools.ToolGetChatDetails, id); denied {
			t.Fatal("working chat should become available again")
		}
	}
}

func TestRealCatalogOverHTTP(t *testing.T) {
	catalog := newFakeData(t).catalog()
	calls := []struct {
		tool string
		args map[string]any
	}{
		{readtools.ToolSearchChats, nil},
		{readtools.ToolSearchMessages, map[string]any{"query": "заказ"}},
		{readtools.ToolGetChatDetails, map[string]any{"chat_id": 101}},
		{readtools.ToolListAlerts, map[string]any{}},
		{readtools.ToolGetDashboardStats, nil},
	}

	t.Run("owner", func(t *testing.T) {
		session := connect(t, newServer(t, catalog, 0, as(ownerClaims(1))), "")
		if names := toolNames(t, session); !slices.Equal(names, allTools) {
			t.Errorf("tools = %v", names)
		}
		for _, call := range calls {
			text, isError := callTool(t, session, call.tool, call.args)
			want := "101"
			if call.tool == readtools.ToolGetDashboardStats {
				want = "42"
			}
			if isError || !strings.Contains(text, want) {
				t.Errorf("%s: isError=%v, text %s", call.tool, isError, text)
			}
		}
	})

	t.Run("manager", func(t *testing.T) {
		session := connect(t, newServer(t, catalog, 0, as(managerClaims(2, 10))), "")
		if names := toolNames(t, session); !slices.Equal(names, allTools[:4]) {
			t.Errorf("tools = %v", names)
		}
		for _, call := range calls[:4] {
			text, isError := callTool(t, session, call.tool, call.args)
			if isError || !strings.Contains(text, "101") || strings.Contains(text, "102") {
				t.Errorf("%s: isError=%v, text %s", call.tool, isError, text)
			}
		}
		for _, tc := range []struct {
			tool string
			args map[string]any
			want string
		}{
			{readtools.ToolGetDashboardStats, nil, "forbidden"},
			{readtools.ToolGetChatDetails, map[string]any{"chat_id": 102}, "not found"},
			{readtools.ToolGetChatDetails, nil, "chat_id"},
			{readtools.ToolSearchChats, map[string]any{"limit": 1000}, "limit"},
			{readtools.ToolSearchChats, map[string]any{"company_id": 2}, "unknown argument"},
			{"delete_chat", nil, "unknown tool"},
		} {
			if text, isError := callTool(t, session, tc.tool, tc.args); !isError || !strings.Contains(text, tc.want) {
				t.Errorf("%s(%v): isError=%v, text %s, want %q", tc.tool, tc.args, isError, text, tc.want)
			}
		}
	})

	t.Run("other company", func(t *testing.T) {
		claims := domain.AuthClaims{UserID: 3, CompanyID: 2, Role: domain.RoleOwner}
		session := connect(t, newServer(t, catalog, 0, as(claims)), "")
		for _, call := range calls[:4] {
			if text, _ := callTool(t, session, call.tool, call.args); strings.Contains(text, "101") || strings.Contains(text, "заказ") {
				t.Errorf("%s leaked another company: %s", call.tool, text)
			}
		}
	})
}

// Критерий 3 RFC 10: снятие аккаунта с менеджера и смена его сотрудника действуют
// на следующий же запрос с тем же токеном, без переподключения клиента.
func TestReassignmentAppliesToConnectedClient(t *testing.T) {
	data := newFakeData(t)
	var employee atomic.Int64
	employee.Store(10)
	session := connect(t, newServer(t, data.catalog(), 0, func(r *http.Request) context.Context {
		return authenticated(r.Context(), managerClaims(2, employee.Load()))
	}), "")

	check := func(step string, see101, see102 bool) {
		t.Helper()
		for _, call := range []struct {
			tool string
			args map[string]any
		}{
			{readtools.ToolSearchChats, nil},
			{readtools.ToolSearchMessages, map[string]any{"query": "заказ"}},
			{readtools.ToolListAlerts, nil},
		} {
			text, isError := callTool(t, session, call.tool, call.args)
			if isError || strings.Contains(text, "101") != see101 || strings.Contains(text, "102") != see102 {
				t.Errorf("%s: %s: isError=%v, text %s", step, call.tool, isError, text)
			}
		}
		for id, visible := range map[int]bool{101: see101, 102: see102} {
			text, isError := callTool(t, session, readtools.ToolGetChatDetails, map[string]any{"chat_id": id})
			if isError == visible || !visible && text != `{"error":"not found"}` {
				t.Errorf("%s: chat %d: isError=%v, text %s", step, id, isError, text)
			}
		}
	}

	check("before", true, false)
	data.owner101.Store(20)
	check("account reassigned", false, false)
	employee.Store(20)
	check("user moved to the new owner", true, true)
}
