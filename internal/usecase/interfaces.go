package usecase

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

// AccountRepository определяет контракт доступа к данным аккаунтов.
type AccountRepository interface {
	TelegramAccountStateRepository
	Create(ctx context.Context, acc domain.Account) (int64, error)
	GetByID(ctx context.Context, id int64) (*domain.Account, error)
	ListByCompany(ctx context.Context, companyID int64) ([]domain.Account, error)
	ListByEmployee(ctx context.Context, companyID, employeeID int64) ([]domain.Account, error)
	UpdateStatus(ctx context.Context, companyID, id int64, status domain.AccountStatus) error
	AssignEmployee(ctx context.Context, companyID, accountID, employeeID int64) error
}

// TelegramAccountStateRepository ограничивает работу с сессией и её статусом компанией.
// LoadSession возвращает пустой срез для аккаунта без сессии и ErrNotFound при отсутствии строки.
type TelegramAccountStateRepository interface {
	LoadSession(ctx context.Context, companyID, accountID int64) ([]byte, error)
	UpdateSession(ctx context.Context, companyID, accountID int64, data []byte) error
	UpdateLastActivity(ctx context.Context, companyID, accountID int64, at time.Time) error
	UpdateSessionStatus(ctx context.Context, companyID, accountID int64, status domain.AccountStatus) error
}

var (
	ErrTelegramUnavailable    = errors.New("Telegram sync is not configured")
	ErrTelegramSessionInvalid = errors.New("Telegram session is missing or invalid")
	// ErrTelegramSessionMissing means the account has no saved session to log out.
	ErrTelegramSessionMissing = errors.New("Telegram session is missing")
)

// Telegram connect/disconnect errors (RFC 05, 2A). Each wraps a domain error so
// generic mapping keeps working; the handler matches them with errors.Is and
// responds with the RFC texts given after the domain prefix.
var (
	ErrAccountAlreadyConnected = fmt.Errorf("%w: account already connected; disconnect first", domain.ErrConflict)
	ErrAccountSyncRunning      = fmt.Errorf("%w: account sync is running", domain.ErrConflict)
	ErrConnectNoPendingStep    = fmt.Errorf("%w: no connect step awaits input", domain.ErrConflict)
	ErrConnectCodeRequired     = fmt.Errorf("%w: code is required", domain.ErrValidation)
	ErrConnectPasswordRequired = fmt.Errorf("%w: password is required", domain.ErrValidation)
	ErrConnectInvalidCode      = fmt.Errorf("%w: invalid code", domain.ErrValidation)
	ErrConnectInvalidPassword  = fmt.Errorf("%w: invalid password", domain.ErrValidation)
	ErrConnectAttemptsLimit    = fmt.Errorf("%w: too many connect attempts in progress", domain.ErrUnavailable)
)

// TelegramConnector runs in-memory Telegram login attempts keyed by
// (companyID, accountID) and logs out saved sessions.
//   - Start begins an attempt for the account loaded from the database and returns
//     its first observable state; the same mode during a non-terminal attempt
//     returns the current state, another mode replaces the attempt.
//   - Status reports false when there is no attempt.
//   - Confirm submits a code or 2FA password; it returns ErrConnectNoPendingStep,
//     ErrConnectCodeRequired, ErrConnectPasswordRequired, ErrConnectInvalidCode or
//     ErrConnectInvalidPassword for input that cannot be applied.
//   - Cancel stops the attempt and waits for its goroutine to finish.
//   - LogOut ends the saved session in Telegram; it returns ErrTelegramSessionMissing
//     when the account has no saved session.
//
// Start returns ErrConnectAttemptsLimit when too many attempts are in progress.
type TelegramConnector interface {
	Start(ctx context.Context, account domain.Account, mode domain.ConnectMode) (domain.ConnectState, error)
	Status(companyID, accountID int64) (domain.ConnectState, bool)
	Confirm(ctx context.Context, companyID, accountID int64, code, password string) (domain.ConnectState, error)
	Cancel(companyID, accountID int64) domain.ConnectState
	LogOut(ctx context.Context, companyID, accountID int64) error
}

// TelegramEnrollmentRepository reads and changes an account's Telegram enrollment
// strictly by the (companyID, accountID) pair.
type TelegramEnrollmentRepository interface {
	// LoadTelegramEnrollment returns ErrNotFound for a missing or foreign account.
	LoadTelegramEnrollment(ctx context.Context, companyID, accountID int64) (domain.Account, error)
	// ActivateTelegramSession saves a verified session if the account identity
	// is unchanged since loading; otherwise it returns ErrConflict.
	ActivateTelegramSession(ctx context.Context, account domain.Account, userID int64, ciphertext []byte) error
	// Disconnect clears the session and sets status disconnected; it is idempotent.
	Disconnect(ctx context.Context, companyID, accountID int64) error
}

// TelegramDialog содержит метаданные собеседника для чтения истории той же сессией.
type TelegramDialog struct {
	TelegramUserID int64
	Name           string
	Username       string
	UnreadCount    int
	LastMessageAt  time.Time
}

// TelegramAccountReader действует только внутри вызова TelegramSyncClient.WithAccount.
type TelegramAccountReader interface {
	ListDialogs(ctx context.Context) ([]TelegramDialog, error)
	// ListHistory читает диалог из ListDialogs той же сессии и возвращает полную
	// выборку после afterID в порядке возрастания ID.
	// Внутренний ChatID заполняет вызывающий код при сохранении сообщений.
	ListHistory(ctx context.Context, dialog TelegramDialog, afterID int64) ([]domain.Message, error)
}

type TelegramSyncClient interface {
	WithAccount(ctx context.Context, companyID, accountID int64, fn func(context.Context, TelegramAccountReader) error) error
}

// SyncAccountRef identifies an account without exposing its session.
type SyncAccountRef struct {
	CompanyID int64
	AccountID int64
}

type SyncDialogResult struct {
	ChatID      int64
	NewChat     bool
	NewMessages int
}

// SyncRepository persists a complete dialog change atomically. The network
// reader runs outside the transaction and may safely retry a committed batch.
type SyncRepository interface {
	ListSyncAccounts(ctx context.Context) ([]SyncAccountRef, error)
	SyncAccountStatus(ctx context.Context, companyID, accountID int64) (domain.AccountStatus, error)
	DialogCheckpoint(ctx context.Context, companyID, accountID, telegramUserID int64) (int64, error)
	ImportDialog(ctx context.Context, companyID, accountID int64, dialog TelegramDialog, messages []domain.Message) (SyncDialogResult, error)
}

// FirstImportRepository persists the initial import independently of any
// browser session. A lease limits how long one worker owns a claimed job.
type FirstImportRepository interface {
	ClaimFirstImport(ctx context.Context, leaseToken string, leaseDuration time.Duration) (*domain.FirstImport, error)
	FinishFirstImport(ctx context.Context, companyID, accountID int64, leaseToken, failure string) error
	GetFirstImport(ctx context.Context, companyID, accountID int64) (domain.FirstImport, error)
	RetryFirstImport(ctx context.Context, companyID, accountID int64) (domain.FirstImport, error)
}

// EmployeeRepository определяет контракт доступа к данным сотрудников.
type EmployeeRepository interface {
	Create(ctx context.Context, emp domain.Employee) (int64, error)
	GetByID(ctx context.Context, id int64) (*domain.Employee, error)
	ListByCompany(ctx context.Context, companyID int64) ([]domain.Employee, error)
	Update(ctx context.Context, emp domain.Employee) error
	Deactivate(ctx context.Context, companyID, id int64, transfers []domain.AccountTransfer) error
}

// CompanyRepository определяет контракт доступа к данным компании.
type CompanyRepository interface {
	Create(ctx context.Context, comp domain.Company) (int64, error)
	GetByID(ctx context.Context, id int64) (*domain.Company, error)
	Update(ctx context.Context, id int64, patch domain.CompanyPatch) (*domain.Company, error)
}

// UserRepository определяет контракт доступа к пользователям системы.
type UserRepository interface {
	Create(ctx context.Context, user domain.User) (int64, error)
	GetByID(ctx context.Context, id int64) (*domain.User, error)
	GetByEmail(ctx context.Context, email string) (*domain.User, error)
	ListByCompany(ctx context.Context, companyID int64) ([]domain.User, error)
}

// AuthRepository owns the transactions that create companies and credentials.
type AuthRepository interface {
	Register(ctx context.Context, company domain.Company, employee domain.Employee, owner domain.User) (domain.Company, domain.User, error)
	GetByEmail(ctx context.Context, email string) (*domain.User, error)
	GetByCompanyAndID(ctx context.Context, companyID, userID int64) (*domain.User, error)
	HasActiveManager(ctx context.Context, companyID, userID, employeeID int64) (bool, error)
	InviteManager(ctx context.Context, user domain.User) (domain.User, error)
}

// APITokenRepository хранит API-токены. Секрет в репозиторий не передаётся, только его хеш.
type APITokenRepository interface {
	// CreateWithinLimit заполняет ID и CreatedAt. Если у пользователя уже maxActive активных
	// токенов → ErrConflict.
	CreateWithinLimit(ctx context.Context, token *domain.APIToken, maxActive int) error
	// ListByCompany возвращает метаданные без TokenHash; userID = nil — токены всей компании.
	ListByCompany(ctx context.Context, companyID int64, userID *int64) ([]domain.APIToken, error)
	// Revoke идемпотентен. Токена нет или он недоступен (userID не nil и токен чужой) → ErrNotFound.
	Revoke(ctx context.Context, companyID, tokenID int64, userID *int64) error
	// GetIdentityByHash возвращает и недействительные токены (отозванные, истёкшие, с другой
	// компанией пользователя): доступ проверяет вызывающий. Неизвестный хеш → ErrNotFound.
	GetIdentityByHash(ctx context.Context, tokenHash string) (*domain.APITokenIdentity, error)
	// TouchLastUsed обновляет last_used_at не чаще раза в минуту.
	TouchLastUsed(ctx context.Context, companyID, tokenID int64) error
}

// MessageRepository определяет контракт доступа к сообщениям диалогов.
type MessageRepository interface {
	Create(ctx context.Context, msg domain.Message) (int64, error)
	ListByChat(ctx context.Context, companyID, chatID int64, limit, offset int) ([]domain.Message, error)
}

// AccessLogRepository records successful authenticated history reads.
type AccessLogRepository interface {
	RecordMessageRead(ctx context.Context, companyID, userID, chatID int64) error
}

// ContactRepository определяет контракт доступа к данным контактов.
type ContactRepository interface {
	Create(ctx context.Context, c domain.Contact) (int64, error)
	GetByID(ctx context.Context, id int64) (*domain.Contact, error)
	GetByTelegramID(ctx context.Context, companyID, tgUserID int64) (*domain.Contact, error)
	ListByCompany(ctx context.Context, companyID int64) ([]domain.Contact, error)
}

// ChatRepository определяет контракт доступа к данным чатов.
type ChatRepository interface {
	Create(ctx context.Context, chat domain.Chat) (int64, error)
	GetByID(ctx context.Context, id int64) (*domain.Chat, error)
	ListByCompany(ctx context.Context, companyID int64, status *domain.ChatStatus, employeeID *int64) ([]domain.Chat, error)
	ListByFilter(ctx context.Context, filter domain.ChatFilter) ([]domain.Chat, error)
	UpdateStatus(ctx context.Context, companyID, id int64, status domain.ChatStatus, source domain.StatusSource) error
	UpdateAutoStatus(ctx context.Context, companyID, chatID int64, status domain.ChatStatus) error
}

// messageAutoStatusRepository applies suggestions only to the analyzed snapshot.
type messageAutoStatusRepository interface {
	UpdateAutoStatusForMessage(ctx context.Context, companyID, chatID, messageID int64, status domain.ChatStatus) error
}

// ConfirmedPersonalChatRepository reads chat privacy and the count needed to page its history.
type ConfirmedPersonalChatRepository interface {
	IsConfirmedPersonalChat(ctx context.Context, companyID, chatID int64) (bool, error)
	CountConfirmedPersonalMessages(ctx context.Context, companyID, chatID int64) (int, error)
}

// TagRepository stores a company catalog and tag assignments on accessible chats.
type TagRepository interface {
	ListTags(ctx context.Context, companyID int64) ([]domain.Tag, error)
	CreateTag(ctx context.Context, tag domain.Tag) (*domain.Tag, error)
	UpdateTag(ctx context.Context, companyID, id int64, patch domain.TagPatch) (*domain.Tag, error)
	DeleteTag(ctx context.Context, companyID, id int64) error
	AttachTag(ctx context.Context, companyID, chatID, tagID int64) error
	DetachTag(ctx context.Context, companyID, chatID, tagID int64) error
	ListChatTags(ctx context.Context, companyID, chatID int64) ([]domain.Tag, error)
}

// AccountDailyStatsRepository определяет контракт доступа к дневной аналитике аккаунтов.
type AccountDailyStatsRepository interface {
	Upsert(ctx context.Context, stats domain.AccountDailyStats) error
	IncrementCounters(ctx context.Context, accountID int64, day time.Time, messagesIn, messagesOut, newContacts int) error
	GetByAccountAndDateRange(ctx context.Context, companyID, accountID int64, from, to time.Time) ([]domain.AccountDailyStats, error)
	GetByCompanyAndDateRange(ctx context.Context, companyID int64, from, to time.Time) ([]domain.AccountDailyStats, error)
	GetDashboard(ctx context.Context, companyID int64, from, to time.Time) (*domain.DashboardStats, error)
	GetAccountRatings(ctx context.Context, companyID int64, from, to time.Time) ([]domain.AccountRating, error)
}

// EmployeeMetricsRepository группирует события по назначениям на момент события.
type EmployeeMetricsRepository interface {
	GetEmployeeMetrics(ctx context.Context, companyID int64, from, to time.Time, filters domain.MetricFilters) (*domain.EmployeeMetricRows, error)
}

// MetricGroupsRepository возвращает общий итог и разрезы за календарный период.
type MetricGroupsRepository interface {
	GetMetricGroups(ctx context.Context, companyID int64, from, to time.Time, groupBy string, filters domain.MetricFilters) (*domain.MetricGroups, error)
}

// MetricHistoryRepository returns daily totals keyed by company-local calendar date.
type MetricHistoryRepository interface {
	GetMetricHistory(ctx context.Context, companyID int64, from, to time.Time, groupBy string, filters domain.MetricFilters, alerts bool) (map[string]domain.AssignmentMetrics, error)
}

// MetricChatsRepository returns distinct contributing chats in ascending chat ID order.
type MetricChatsRepository interface {
	GetMetricChats(ctx context.Context, companyID int64, query domain.MetricChatQuery) ([]domain.MetricChat, error)
}

// MetricNotificationRepository records threshold transitions and per-owner read state.
type MetricNotificationRepository interface {
	ListMetricWatches(ctx context.Context, afterID int64, limit int) ([]domain.MetricWatch, error)
	RecordMetricCheck(ctx context.Context, watch domain.MetricWatch, checkedAt time.Time, n *domain.MetricNotification) (bool, error)
	ListMetricNotifications(ctx context.Context, companyID, userID, beforeID int64, limit int) (*domain.MetricNotificationPage, error)
	MarkMetricNotificationsRead(ctx context.Context, companyID, userID, throughID int64) error
}

// MetricWidgetRepository хранит виджеты в пределах одной компании.
type MetricWidgetRepository interface {
	ListMetricWidgets(ctx context.Context, companyID int64) ([]domain.MetricWidget, error)
	CreateMetricWidget(ctx context.Context, w domain.MetricWidget) (*domain.MetricWidget, error)
	UpdateMetricWidget(ctx context.Context, companyID, id int64, patch domain.MetricWidgetPatch) (*domain.MetricWidget, error)
	DeleteMetricWidget(ctx context.Context, companyID, id int64) error
}

// AlertRepository хранит уведомления и ограничивает операции компанией.
type AlertRepository interface {
	Create(ctx context.Context, alert domain.Alert) (int64, error)
	CreateExpiredNoReply(ctx context.Context, companyID, chatID int64, createdAt time.Time) (int64, error)
	ExistsActive(ctx context.Context, companyID, chatID int64, alertType domain.AlertType) (bool, error)
	FindExpiredNoReplyChats(ctx context.Context) ([]domain.NoReplyChat, error)
	CloseClientReplyWait(ctx context.Context, companyID, chatID, analyzedMessageID int64) error
	ListActiveByCompany(ctx context.Context, companyID int64) ([]domain.Alert, error)
	ListByCompany(ctx context.Context, companyID int64, filter domain.AlertFilter) ([]domain.Alert, error)
	Resolve(ctx context.Context, companyID, id int64) error
}

// AlertRuleRepository extends the alert storage with scoped rule management and custom events.
type AlertRuleRepository interface {
	ListAlertRules(ctx context.Context, companyID int64) ([]domain.AlertRule, error)
	CreateAlertRule(ctx context.Context, rule domain.AlertRule) (*domain.AlertRule, error)
	UpdateAlertRule(ctx context.Context, companyID, id int64, patch domain.AlertRulePatch) (*domain.AlertRule, error)
	DeleteAlertRule(ctx context.Context, companyID, id int64) error
	CreateCustomAlert(ctx context.Context, companyID, chatID int64, match domain.CustomAlertMatch) (int64, error)
}

// ActiveAlertRuleRepository supplies the current criteria for AI analysis.
type ActiveAlertRuleRepository interface {
	ListActiveAlertRules(ctx context.Context, companyID int64) ([]domain.AlertRule, error)
}

// AutoTagRepository supplies and applies automatic assignments for a scoped chat.
type AutoTagRepository interface {
	ListAutoTagCandidates(ctx context.Context, companyID, chatID int64) ([]domain.Tag, error)
	ApplyAutoTags(ctx context.Context, companyID, chatID, analyzedMessageID int64, candidates []domain.Tag) error
}

// ChatSummaryRepository определяет контракт доступа к AI-выжимкам диалогов.
type ChatSummaryRepository interface {
	Upsert(ctx context.Context, companyID int64, summary domain.ChatSummary) error
	GetByChatID(ctx context.Context, companyID, chatID int64) (*domain.ChatSummary, error)
}

// SummaryQueueRepository хранит задания доверенного фонового воркера (RFC 14).
// Продление и завершение устаревшей аренды возвращают domain.ErrConflict.
type SummaryQueueRepository interface {
	EnqueueSummary(ctx context.Context, companyID, chatID int64) error
	// ClaimSummary возвращает (nil, nil), если доступных заданий нет.
	ClaimSummary(ctx context.Context, lease time.Duration) (*domain.SummaryJob, error)
	RenewSummary(ctx context.Context, job domain.SummaryJob, lease time.Duration) error
	FinishSummary(ctx context.Context, job domain.SummaryJob, outcome domain.SummaryOutcome, delay time.Duration) error
	SummaryQueueDepth(ctx context.Context) (int, error)
}

// AnalyzeChatInput — контекст AI-анализа диалога (RFC 02, D3).
type AnalyzeChatInput struct {
	Messages      []domain.Message    // хронологически, не более AI_MAX_MESSAGES
	Previous      *domain.ChatSummary // nil, если саммари ещё нет
	CustomRules   []domain.AlertRule
	AvailableTags []domain.Tag
}

// ClientReplyState describes whether the client is still expecting an answer or action.
type ClientReplyState string

const (
	ClientReplyClosed    ClientReplyState = "closed"
	ClientReplyNeeded    ClientReplyState = "needed"
	ClientReplyUncertain ClientReplyState = "uncertain"
)

// AIAnalysisResult — провалидированный результат AI-анализа диалога.
type AIAnalysisResult struct {
	Topic             string                    `json:"topic"`
	Agreements        string                    `json:"agreements"`
	NextStep          string                    `json:"next_step"`
	OpenQuestions     string                    `json:"open_questions"`
	Risk              domain.RiskLevel          `json:"risk"`
	SuggestedStatus   *domain.ChatStatus        `json:"suggested_status,omitempty"` // nil — не менять статус
	AlertTypes        []domain.AlertType        `json:"alert_types,omitempty"`      // после фильтрации в internal/ai: только complaint|refusal|negative|urgent, без дублей
	ClientReplyState  ClientReplyState          `json:"client_reply_state,omitempty"`
	AnalyzedMessageID int64                     `json:"-"` // Set by the usecase from the stored messages, never by the model.
	CustomMatches     []domain.CustomAlertMatch `json:"-"`
	SuggestedTagIDs   []int64                   `json:"-"`
}

// ChatSummarizer строит AI-выжимку диалога. Реализуется internal/ai.
type ChatSummarizer interface {
	AnalyzeChat(ctx context.Context, in AnalyzeChatInput) (*AIAnalysisResult, error)
}

type summaryReadinessChecker interface {
	CheckSummaryReady(ctx context.Context) error
}

// ChatAnalysisHandler применяет результат анализа (автостатусы и алерты, трек 2B).
type ChatAnalysisHandler interface {
	HandleAnalysis(ctx context.Context, companyID, chatID int64, res AIAnalysisResult) error
}

// ErrAIRetryable — retryable-маркер для фоновой очереди (D6); оборачивается вместе с domain.ErrUnavailable.
var ErrAIRetryable = errors.New("ai: retryable")

// RetryAfterError exposes the provider's Retry-After hint on retryable AI errors.
// A negative duration means the hint is absent or invalid. Zero means retry immediately.
type RetryAfterError interface {
	error
	RetryAfter() time.Duration
}

// RecentMessageRepository — узкий интерфейс последних сообщений чата (2A).
type RecentMessageRepository interface {
	// Последние limit сообщений чата компании в хронологическом порядке (ASC).
	ListLatestByChat(ctx context.Context, companyID, chatID int64, limit int) ([]domain.Message, error)
}

// SearchRepository — PostgreSQL-часть поиска по сообщениям (RFC 09): очередь
// индексации search_index_outbox и чтение выдачи. PostgreSQL остаётся
// источником истины для выдачи.
type SearchRepository interface {
	// ClaimOutboxBatch арендует до limit готовых событий на lease: новые
	// (attempts = 0) раньше повторов, результат отсортирован по id. limit <= 0
	// или lease <= 0 → ErrValidation. Внутренний вызов воркера без claims.
	ClaimOutboxBatch(ctx context.Context, limit int, lease time.Duration) ([]domain.SearchOutboxEvent, error)
	// LoadSearchDocuments пропускает удалённые сообщения и подтверждённые
	// личные чаты до отправки на индексацию. Внутренний вызов воркера без claims.
	LoadSearchDocuments(ctx context.Context, messageIDs []int64) ([]domain.SearchDocument, error)
	// CompleteOutbox удаляет обработанные события.
	CompleteOutbox(ctx context.Context, ids []int64) error
	// FailOutbox увеличивает attempts, сохраняет reason и откладывает повтор с backoff.
	FailOutbox(ctx context.Context, ids []int64, reason string) error
	// EnqueueCompanyMessages ставит рабочие сообщения компании в очередь; только owner
	// (или внутренний вызов без claims). Возвращает число поставленных событий.
	EnqueueCompanyMessages(ctx context.Context, companyID int64) (int64, error)
	// ListPersonalChatIDs возвращает подтверждённые личные чаты компании
	// для исключения из кандидатов индекса до отбора top-k.
	ListPersonalChatIDs(ctx context.Context, companyID int64) ([]int64, error)
	// LoadMessagesForSearch повторно загружает кандидатов с ограничением компанией
	// и, для менеджера, его текущими аккаунтами; недоступные ID отбрасываются,
	// порядок результата произвольный, Snippet содержит полный текст.
	LoadMessagesForSearch(ctx context.Context, companyID int64, messageIDs []int64) ([]domain.MessageSearchItem, error)
	// SearchMessagesFallback — поиск подстроки в PostgreSQL при недоступном индексе
	// с теми же ограничениями доступа; порядок — sent_at DESC, id DESC.
	SearchMessagesFallback(ctx context.Context, companyID int64, q domain.MessageSearchQuery) ([]domain.MessageSearchItem, error)
}

// SearchAccessLogRepository записывает в журнал доступа чаты, сообщения которых
// попали в выдачу поиска: по одной записи на уникальный chat_id, все или ни одной.
type SearchAccessLogRepository interface {
	RecordMessageSearch(ctx context.Context, companyID, userID int64, chatIDs []int64) error
}

// MessageSearchIndex — поисковый индекс сообщений (OpenSearch). Фильтр
// domain.MessageSearchFilter применяется до отбора топ-k. Отключённый,
// недоступный бэкенд, отсутствующий индекс или таймаут → ErrUnavailable;
// невалидный ответ → ErrBadGateway.
type MessageSearchIndex interface {
	// EnsureIndex создаёт индекс, если его нет; вызывается перед каждой пачкой и перед самим bulk-запросом.
	EnsureIndex(ctx context.Context) error
	// IndexDocuments выполняет bulk upsert с _id = MessageID; ошибка — если хотя
	// бы один документ не принят.
	IndexDocuments(ctx context.Context, docs []domain.SearchDocument) error
	// SearchFulltext возвращает до k кандидатов по убыванию релевантности.
	SearchFulltext(ctx context.Context, query string, f domain.MessageSearchFilter, k int) ([]domain.SearchHit, error)
	// SearchVector возвращает до k ближайших соседей по убыванию близости.
	SearchVector(ctx context.Context, vector []float32, f domain.MessageSearchFilter, k int) ([]domain.SearchHit, error)
}

// EmbeddingClient строит эмбеддинги текстов. Результат содержит ровно
// len(texts) векторов настроенной размерности в порядке входа, иначе
// ErrBadGateway. Отклонённый провайдером запрос (в том числе из-за одного
// текста) → ErrBadGateway; отказ или таймаут провайдера → ErrUnavailable.
type EmbeddingClient interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// queryEmbedder protects and embeds a search query in a single pass.
type queryEmbedder interface {
	EmbedQuery(ctx context.Context, query string) (vector []float32, redacted bool, err error)
}
