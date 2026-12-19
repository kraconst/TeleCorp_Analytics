// Package readtools — каталог read-only инструментов для LLM и MCP-клиентов
// (RFC 10). Инструменты обращаются к данным только через usecase-слой и
// наследуют права вызывающего из контекста.
package readtools

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

// Имена инструментов каталога.
const (
	ToolSearchChats       = "search_chats"
	ToolSearchMessages    = "search_messages"
	ToolGetChatDetails    = "get_chat_details"
	ToolListAlerts        = "list_alerts"
	ToolGetDashboardStats = "get_dashboard_stats"
)

const (
	// DefaultMaxContentChars — предел размера ToolResult.Content в символах.
	DefaultMaxContentChars = 12000
	// MinMaxContentChars — наименьший допустимый предел: в него всегда
	// помещается результат без элементов.
	MinMaxContentChars = 2000
)

// ChatReader — чтение чатов. Реализуется usecase.ChatUsecase.
type ChatReader interface {
	ListByFilter(ctx context.Context, filter domain.ChatFilter) ([]domain.Chat, error)
	GetDetails(ctx context.Context, companyID, id int64) (*usecase.ChatDetails, error)
}

// MessageReader — последние сообщения чата; сам пишет журнал доступа.
// Реализуется usecase.MessageUsecase.
type MessageReader interface {
	ListRecentByChat(ctx context.Context, companyID, chatID int64, limit int) ([]domain.Message, error)
}

// MessageSearcher — поиск сообщений; сам пишет журнал доступа. Реализуется
// usecase.SearchUsecase.
type MessageSearcher interface {
	Search(ctx context.Context, companyID int64, q domain.MessageSearchQuery) (domain.MessageSearchResult, error)
}

// AlertLister — чтение алертов. Реализуется usecase.AlertUsecase.
type AlertLister interface {
	ListByCompany(ctx context.Context, companyID int64, filter domain.AlertFilter) ([]domain.Alert, error)
}

// DashboardReader — сводка компании. Реализуется usecase.AccountDailyStatsUsecase.
type DashboardReader interface {
	GetDashboard(ctx context.Context, companyID int64, from, to time.Time) (*domain.DashboardStats, error)
}

var (
	_ ChatReader      = (*usecase.ChatUsecase)(nil)
	_ MessageReader   = (*usecase.MessageUsecase)(nil)
	_ MessageSearcher = (*usecase.SearchUsecase)(nil)
	_ AlertLister     = (*usecase.AlertUsecase)(nil)
	_ DashboardReader = (*usecase.AccountDailyStatsUsecase)(nil)
)

// Dependencies — источники данных каталога. Инструмент, которому не хватает
// зависимости, не показывается в List, а его вызов возвращает ErrUnavailable.
type Dependencies struct {
	Chats     ChatReader
	Messages  MessageReader
	Search    MessageSearcher
	Alerts    AlertLister
	Dashboard DashboardReader
	// MaxContentChars — предел размера Content в символах: <= 0 —
	// DefaultMaxContentChars, меньше MinMaxContentChars — MinMaxContentChars.
	MaxContentChars int
}

// Catalog — набор read-only инструментов. Безопасен для параллельных вызовов.
type Catalog struct {
	deps  Dependencies
	tools []tool
	now   func() time.Time
}

type tool struct {
	spec      domain.ToolSpec
	input     inputSchema
	ownerOnly bool
	available bool
	run       func(ctx context.Context, companyID int64, args json.RawMessage) (domain.ToolResult, error)
}

// NewCatalog создаёт каталог. Typed-nil зависимости считаются отсутствующими.
func NewCatalog(deps Dependencies) *Catalog {
	if isNil(deps.Chats) {
		deps.Chats = nil
	}
	if isNil(deps.Messages) {
		deps.Messages = nil
	}
	if isNil(deps.Search) {
		deps.Search = nil
	}
	if isNil(deps.Alerts) {
		deps.Alerts = nil
	}
	if isNil(deps.Dashboard) {
		deps.Dashboard = nil
	}
	if deps.MaxContentChars <= 0 {
		deps.MaxContentChars = DefaultMaxContentChars
	}
	deps.MaxContentChars = max(deps.MaxContentChars, MinMaxContentChars)

	c := &Catalog{deps: deps, now: time.Now}
	c.tools = []tool{
		{
			spec: domain.ToolSpec{
				Name: ToolSearchChats,
				Description: "Находит чаты по имени или username контакта, тексту сообщений, статусу, тегу, признакам и дате последнего сообщения. " +
					"Без аргументов возвращает последние активные чаты. Тексты сообщений не возвращает: для них есть search_messages и get_chat_details. " +
					"Подходящих чатов может быть больше, чем limit.",
			},
			input:     searchChatsInput,
			available: deps.Chats != nil,
			run:       c.searchChats,
		},
		{
			spec: domain.ToolSpec{
				Name: ToolSearchMessages,
				Description: "Ищет сообщения во всех доступных чатах по смыслу и словам и возвращает фрагменты с chat_id. " +
					"degraded=true означает, что поиск работал в резервном режиме и мог найти не всё.",
			},
			input:     searchMessagesInput,
			available: deps.Search != nil && deps.Chats != nil,
			run:       c.searchMessages,
		},
		{
			spec: domain.ToolSpec{
				Name: ToolGetChatDetails,
				Description: "Возвращает карточку чата, AI-саммари (null, если его нет) и последние сообщения в хронологическом порядке. " +
					"direction: in — написал клиент, out — ответила компания.",
			},
			input:     chatDetailsInput,
			available: deps.Chats != nil && deps.Messages != nil,
			run:       c.chatDetails,
		},
		{
			spec: domain.ToolSpec{
				Name: ToolListAlerts,
				Description: fmt.Sprintf("Возвращает алерты о проблемах в чатах, сначала новые, не больше %d. "+
					"total — сколько всего алертов подходит под фильтр.", maxAlerts),
			},
			input:     listAlertsInput,
			available: deps.Alerts != nil && deps.Chats != nil,
			run:       c.listAlerts,
		},
		{
			spec: domain.ToolSpec{
				Name: ToolGetDashboardStats,
				Description: "Возвращает сводные показатели всей компании за период: сообщения, активные чаты, новые контакты и среднее время ответа в секундах. " +
					"unanswered_chats — число чатов без ответа на текущий момент, а не за период. Доступно только владельцу.",
			},
			input:     dashboardInput,
			ownerOnly: true,
			available: deps.Dashboard != nil,
			run:       c.dashboardStats,
		},
	}
	for i := range c.tools {
		c.tools[i].spec.InputSchema = c.tools[i].input.jsonSchema()
	}
	return c
}

// List возвращает инструменты, доступные вызывающему. Результат никогда не nil;
// без компании в контексте или с некорректными правами он пуст.
func (c *Catalog) List(ctx context.Context) []domain.ToolSpec {
	specs := make([]domain.ToolSpec, 0, len(c.tools))
	_, manager, err := callerScope(ctx)
	if err != nil {
		return specs
	}
	for _, t := range c.tools {
		if !t.available || t.ownerOnly && manager {
			continue
		}
		spec := t.spec
		spec.InputSchema = append(json.RawMessage(nil), spec.InputSchema...)
		specs = append(specs, spec)
	}
	return specs
}

// Call выполняет инструмент с правами вызывающего; компания берётся только из
// контекста. Неизвестный инструмент или неверные аргументы — ErrValidation,
// нет компании или прав — ErrForbidden, нет зависимости — ErrUnavailable.
func (c *Catalog) Call(ctx context.Context, name string, args json.RawMessage) (domain.ToolResult, error) {
	companyID, manager, err := callerScope(ctx)
	if err != nil {
		return domain.ToolResult{}, err
	}
	for _, t := range c.tools {
		if t.spec.Name != name {
			continue
		}
		if t.ownerOnly && manager {
			return domain.ToolResult{}, fmt.Errorf("%w: tool %s is available to the company owner only", domain.ErrForbidden, name)
		}
		if !t.available {
			return domain.ToolResult{}, fmt.Errorf("%w: tool %s is not configured", domain.ErrUnavailable, name)
		}
		result, err := t.run(ctx, companyID, args)
		if err != nil {
			return domain.ToolResult{}, fmt.Errorf("tool %s: %w", name, err)
		}
		return result, nil
	}
	return domain.ToolResult{}, fmt.Errorf("%w: unknown tool %q", domain.ErrValidation, clip(name, maxEchoRunes))
}

// callerScope возвращает компанию вызывающего и признак менеджера.
func callerScope(ctx context.Context) (companyID int64, manager bool, err error) {
	companyID, ok := domain.CompanyScopeFrom(ctx)
	if !ok {
		return 0, false, fmt.Errorf("%w: company is not defined", domain.ErrForbidden)
	}
	employee, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return 0, false, err
	}
	return companyID, employee != nil, nil
}

func isNil(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}
