package domain

import "time"

// SearchMode — режим поиска по сообщениям.
type SearchMode string

const (
	SearchModeAuto     SearchMode = "auto"
	SearchModeHybrid   SearchMode = "hybrid"
	SearchModeFulltext SearchMode = "fulltext"
	SearchModeVector   SearchMode = "vector"
	// SearchModePostgres — резервный поиск в PostgreSQL; встречается только в mode_used.
	SearchModePostgres SearchMode = "postgres"
)

// Valid сообщает, является ли режим допустимым значением параметра запроса
// (auto, hybrid, fulltext, vector). SearchModePostgres запросом не задаётся.
func (m SearchMode) Valid() bool {
	switch m {
	case SearchModeAuto, SearchModeHybrid, SearchModeFulltext, SearchModeVector:
		return true
	default:
		return false
	}
}

// Ограничения поиска по сообщениям.
const (
	// MaxSearchQueryRunes — максимальная длина строки запроса в символах после trim.
	MaxSearchQueryRunes = 500
	// DefaultSearchLimit — размер выдачи, если limit не задан.
	DefaultSearchLimit = 20
	// MaxSearchLimit — максимальный размер выдачи.
	MaxSearchLimit = 50
	// SearchSnippetRunes — максимальная длина сниппета в символах.
	SearchSnippetRunes = 200
)

// MessageSearchQuery — запрос пользователя после разбора в handler.
type MessageSearchQuery struct {
	Query      string
	Mode       SearchMode
	AccountID  *int64
	EmployeeID *int64
	ChatID     *int64
	// From — начало дня UTC включительно.
	From *time.Time
	// To — начало дня UTC включительно (верхняя граница — To+24h исключительно).
	To    *time.Time
	Limit int
}

// MessageSearchFilter — ограничения, которые применяются в индексе до отбора топ-K.
type MessageSearchFilter struct {
	CompanyID int64
	// AccountIDs — nil означает все аккаунты компании; непустой срез — только эти аккаунты.
	AccountIDs []int64
	// ExcludedChatIDs задаётся сервером для исключения личных чатов до ранжирования.
	ExcludedChatIDs []int64
	ChatID          *int64
	From            *time.Time
	// To — как в MessageSearchQuery: верхняя граница To+24h исключительно.
	To *time.Time
}

// SearchHit — кандидат из поискового индекса.
type SearchHit struct {
	MessageID int64
	Score     float64
}

// MessageSearchItem — элемент выдачи поиска по сообщениям.
type MessageSearchItem struct {
	ChatID      int64     `json:"chat_id" db:"chat_id"`
	MessageID   int64     `json:"message_id" db:"message_id"`
	AccountID   int64     `json:"account_id" db:"account_id"`
	ContactName string    `json:"contact_name" db:"contact_name"`
	Snippet     string    `json:"snippet" db:"snippet"`
	SentAt      time.Time `json:"sent_at" db:"sent_at"`
	Score       float64   `json:"score" db:"-"`
}

// MessageSearchResult — ответ поиска по сообщениям. Items никогда не nil.
type MessageSearchResult struct {
	ModeUsed SearchMode          `json:"mode_used"`
	Degraded bool                `json:"degraded"`
	Items    []MessageSearchItem `json:"items"`
}

// SearchOutboxEvent — строка очереди search_index_outbox.
type SearchOutboxEvent struct {
	ID        int64 `db:"id"`
	CompanyID int64 `db:"company_id"`
	MessageID int64 `db:"message_id"`
	Attempts  int   `db:"attempts"`
}

// SearchDocument — документ для индексации; поля берутся из PostgreSQL.
type SearchDocument struct {
	MessageID int64     `db:"message_id"`
	CompanyID int64     `db:"company_id"`
	AccountID int64     `db:"account_id"`
	ChatID    int64     `db:"chat_id"`
	SentAt    time.Time `db:"sent_at"`
	Text      string    `db:"text"`
	// Embedding — nil означает индексацию без вектора.
	Embedding []float32 `db:"-"`
}

// ReindexResult — ответ постановки сообщений компании в очередь индексации.
type ReindexResult struct {
	Queued int64 `json:"queued"`
}
