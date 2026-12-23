package readtools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

const (
	ownChat     = int64(101) // компания 1, сотрудник 10
	foreignChat = int64(102) // компания 1, сотрудник 20
	otherChat   = int64(201) // компания 2
)

var baseTime = time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

// world — общие данные для фейковых репозиториев под реальными usecase.
type world struct {
	accounts  map[int64]*domain.Account
	contacts  map[int64]*domain.Contact
	chats     []domain.Chat
	messages  map[int64][]domain.Message
	summaries map[int64]*domain.ChatSummary
	alerts    []domain.Alert

	lastFilter    domain.ChatFilter
	dashboardFrom time.Time
	dashboardTo   time.Time
	dashboardRuns int
	readLog       []int64
	searchLog     [][]int64
	// afterList имитирует отзыв доступа между списком и карточками.
	afterList func()
}

func newWorld() *world {
	w := &world{
		accounts: map[int64]*domain.Account{
			1: {ID: 1, CompanyID: 1, EmployeeID: 10},
			2: {ID: 2, CompanyID: 1, EmployeeID: 20},
			3: {ID: 3, CompanyID: 2, EmployeeID: 30},
		},
		contacts: map[int64]*domain.Contact{
			1: {ID: 1, CompanyID: 1, TelegramUserID: 5550001112, Name: "Анна Первая", Username: "anna_first"},
			2: {ID: 2, CompanyID: 1, TelegramUserID: 5550001113, Name: "Борис Второй", Username: "boris_second"},
			3: {ID: 3, CompanyID: 2, TelegramUserID: 5550001114, Name: "Вера Третья", Username: "vera_third"},
		},
		messages:  map[int64][]domain.Message{},
		summaries: map[int64]*domain.ChatSummary{},
	}
	for i, id := range []int64{ownChat, foreignChat, otherChat} {
		w.chats = append(w.chats, domain.Chat{
			ID: id, AccountID: int64(i + 1), ContactID: int64(i + 1), Status: domain.ChatStatusUnhappy,
			Priority: domain.ChatPriorityNormal, LastMessageAt: baseTime, LastMessageText: "СЕКРЕТНЫЙ ПОСЛЕДНИЙ ТЕКСТ",
		})
		for n := range 3 {
			w.messages[id] = append(w.messages[id], domain.Message{
				ID: id*10 + int64(n), ChatID: id, TelegramMessageID: int64(n + 1), Direction: domain.MessageDirectionIn,
				Text: fmt.Sprintf("сообщение %d чата %d", n+1, id), SentAt: baseTime.Add(time.Duration(n) * time.Minute),
			})
		}
		w.alerts = append(w.alerts, domain.Alert{
			ID: int64(i + 1), CompanyID: w.accounts[int64(i+1)].CompanyID, ChatID: id, Type: domain.AlertTypeComplaint, CreatedAt: baseTime,
		})
	}
	return w
}

func (w *world) account(chatID int64) *domain.Account {
	for _, chat := range w.chats {
		if chat.ID == chatID {
			return w.accounts[chat.AccountID]
		}
	}
	return nil
}

func (w *world) visible(chatID, companyID int64, employeeID *int64) bool {
	acc := w.account(chatID)
	return acc != nil && acc.CompanyID == companyID && (employeeID == nil || acc.EmployeeID == *employeeID)
}

// listed выполняет afterList один раз после первого списочного запроса.
func (w *world) listed() {
	if hook := w.afterList; hook != nil {
		w.afterList = nil
		hook()
	}
}

// catalog собирает каталог из реальных usecase поверх фейковых репозиториев.
func (w *world) catalog() *Catalog {
	chats, accounts := fakeChats{world: w}, fakeAccounts{world: w}
	messages := usecase.NewMessageUsecase(fakeMessages{world: w}, chats, accounts)
	messages.SetAccessLogRepository(fakeLog{w})
	search := usecase.NewSearchUsecase(fakeSearch{world: w}, accounts, nil, nil)
	search.SetAccessLogRepository(fakeLog{w})
	return NewCatalog(Dependencies{
		Chats:     usecase.NewChatUsecase(chats, fakeContacts{world: w}, fakeSummaries{world: w}, accounts),
		Messages:  messages,
		Search:    search,
		Alerts:    usecase.NewAlertUsecase(fakeAlerts{world: w}, chats, accounts),
		Dashboard: usecase.NewAccountDailyStatsUsecase(fakeStats{world: w}, accounts),
	})
}

type fakeChats struct {
	usecase.ChatRepository
	world *world
}

func (r fakeChats) GetByID(_ context.Context, id int64) (*domain.Chat, error) {
	for _, chat := range r.world.chats {
		if chat.ID == id {
			return &chat, nil
		}
	}
	return nil, domain.ErrNotFound
}

func (r fakeChats) ListByFilter(_ context.Context, f domain.ChatFilter) ([]domain.Chat, error) {
	r.world.lastFilter = f
	var chats []domain.Chat
	for _, chat := range r.world.chats {
		if len(chats) < f.Limit && r.world.visible(chat.ID, f.CompanyID, f.EmployeeID) {
			chats = append(chats, chat)
		}
	}
	r.world.listed()
	return chats, nil
}

type fakeAccounts struct {
	usecase.AccountRepository
	world *world
}

func (r fakeAccounts) GetByID(_ context.Context, id int64) (*domain.Account, error) {
	if acc, ok := r.world.accounts[id]; ok {
		copied := *acc
		return &copied, nil
	}
	return nil, domain.ErrNotFound
}

func (r fakeAccounts) ListByEmployee(_ context.Context, companyID, employeeID int64) ([]domain.Account, error) {
	var accounts []domain.Account
	for _, acc := range r.world.accounts {
		if acc.CompanyID == companyID && acc.EmployeeID == employeeID {
			accounts = append(accounts, *acc)
		}
	}
	return accounts, nil
}

type fakeContacts struct {
	usecase.ContactRepository
	world *world
}

func (r fakeContacts) GetByID(_ context.Context, id int64) (*domain.Contact, error) {
	if contact, ok := r.world.contacts[id]; ok {
		return contact, nil
	}
	return nil, domain.ErrNotFound
}

type fakeSummaries struct {
	usecase.ChatSummaryRepository
	world *world
}

func (r fakeSummaries) GetByChatID(_ context.Context, _, chatID int64) (*domain.ChatSummary, error) {
	if summary, ok := r.world.summaries[chatID]; ok {
		return summary, nil
	}
	return nil, domain.ErrNotFound
}

type fakeMessages struct {
	usecase.MessageRepository
	world *world
}

func (r fakeMessages) ListByChat(context.Context, int64, int64, int, int) ([]domain.Message, error) {
	return nil, errors.New("the first messages must not be read")
}

func (r fakeMessages) ListLatestByChat(_ context.Context, companyID, chatID int64, limit int) ([]domain.Message, error) {
	if !r.world.visible(chatID, companyID, nil) {
		return nil, nil
	}
	messages := r.world.messages[chatID]
	return messages[max(0, len(messages)-limit):], nil
}

type fakeSearch struct {
	usecase.SearchRepository
	world *world
}

// SearchMessagesFallback ограничивает только компанию: чужие аккаунты менеджера
// отсекает сам usecase.
func (r fakeSearch) SearchMessagesFallback(_ context.Context, companyID int64, _ domain.MessageSearchQuery) ([]domain.MessageSearchItem, error) {
	var items []domain.MessageSearchItem
	for _, chat := range r.world.chats {
		if !r.world.visible(chat.ID, companyID, nil) {
			continue
		}
		for _, msg := range r.world.messages[chat.ID] {
			items = append(items, domain.MessageSearchItem{
				ChatID: chat.ID, MessageID: msg.ID, AccountID: chat.AccountID,
				ContactName: r.world.contacts[chat.ContactID].Name, Snippet: msg.Text, SentAt: msg.SentAt,
			})
		}
	}
	r.world.listed()
	return items, nil
}

type fakeAlerts struct {
	usecase.AlertRepository
	world *world
}

func (r fakeAlerts) ListByCompany(ctx context.Context, companyID int64, f domain.AlertFilter) ([]domain.Alert, error) {
	employee, err := domain.ManagerEmployee(ctx, companyID)
	if err != nil {
		return nil, err
	}
	var alerts []domain.Alert
	for _, alert := range r.world.alerts {
		resolved := alert.ResolvedAt != nil
		if !r.world.visible(alert.ChatID, companyID, employee) || f.Type != nil && *f.Type != alert.Type ||
			f.Resolved == domain.AlertResolvedFalse && resolved || f.Resolved == domain.AlertResolvedTrue && !resolved {
			continue
		}
		alerts = append(alerts, alert)
	}
	r.world.listed()
	return alerts, nil
}

type fakeStats struct {
	usecase.AccountDailyStatsRepository
	world *world
}

func (r fakeStats) GetDashboard(_ context.Context, companyID int64, from, to time.Time) (*domain.DashboardStats, error) {
	r.world.dashboardRuns++
	r.world.dashboardFrom, r.world.dashboardTo = from, to
	return &domain.DashboardStats{MessagesIn: int(companyID) * 100, AvgResponseTime: 90*time.Minute + 400*time.Millisecond}, nil
}

type fakeLog struct{ world *world }

func (l fakeLog) RecordMessageRead(_ context.Context, _, _, chatID int64) error {
	l.world.readLog = append(l.world.readLog, chatID)
	return nil
}

func (l fakeLog) RecordMessageSearch(_ context.Context, _, _ int64, chatIDs []int64) error {
	l.world.searchLog = append(l.world.searchLog, slices.Clone(chatIDs))
	return nil
}

func ownerCtx(companyID int64) context.Context {
	return domain.WithAuthClaims(context.Background(), domain.AuthClaims{UserID: 1, CompanyID: companyID, Role: domain.RoleOwner})
}

func managerCtx(companyID, employeeID int64) context.Context {
	return domain.WithAuthClaims(context.Background(), domain.AuthClaims{
		UserID: 2, CompanyID: companyID, Role: domain.RoleManager, EmployeeID: &employeeID,
	})
}

func devCtx() context.Context {
	return domain.WithCompanyScope(context.Background(), 1)
}

func mustCall(t *testing.T, c *Catalog, ctx context.Context, name, args string) domain.ToolResult {
	t.Helper()
	result, err := c.Call(ctx, name, json.RawMessage(args))
	if err != nil {
		t.Fatalf("%s(%s): %v", name, args, err)
	}
	if !json.Valid(result.Content) || result.Chats == nil || result.SensitiveValues == nil {
		t.Fatalf("%s(%s): invalid result %+v", name, args, result)
	}
	return result
}

func chatIDs(result domain.ToolResult) []int64 {
	ids := make([]int64, 0, len(result.Chats))
	for _, chat := range result.Chats {
		ids = append(ids, chat.ID)
	}
	return ids
}

func decodeContent[T any](t *testing.T, result domain.ToolResult) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(result.Content, &v); err != nil {
		t.Fatalf("decode %s: %v", result.Content, err)
	}
	return v
}
