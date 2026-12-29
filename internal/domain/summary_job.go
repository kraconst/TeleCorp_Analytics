package domain

// SummaryJob — ревизия задания, зарезервированная воркером.
type SummaryJob struct {
	CompanyID int64 `json:"company_id" db:"company_id"`
	ChatID    int64 `json:"chat_id" db:"chat_id"`
	Revision  int64 `json:"revision" db:"revision"`
	LeaseID   int64 `json:"lease_id" db:"lease_id"`
	Attempts  int   `json:"attempts" db:"attempts"`
}

type SummaryOutcome string

const (
	SummaryDone    SummaryOutcome = "done"
	SummaryRetry   SummaryOutcome = "retry"
	SummaryFailed  SummaryOutcome = "failed"
	SummaryRelease SummaryOutcome = "release"
)
