package domain

import "time"

type FirstImportStatus string

const (
	FirstImportQueued    FirstImportStatus = "queued"
	FirstImportRunning   FirstImportStatus = "running"
	FirstImportSucceeded FirstImportStatus = "succeeded"
	FirstImportFailed    FirstImportStatus = "failed"
)

// FirstImport is the persisted progress of the initial Telegram account import.
type FirstImport struct {
	CompanyID   int64             `json:"company_id" db:"company_id"`
	AccountID   int64             `json:"account_id" db:"account_id"`
	Status      FirstImportStatus `json:"status" db:"status"`
	NewChats    int               `json:"new_chats" db:"new_chats"`
	NewMessages int               `json:"new_messages" db:"new_messages"`
	Error       string            `json:"error,omitempty" db:"error"`
	UpdatedAt   time.Time         `json:"updated_at" db:"updated_at"`
}
