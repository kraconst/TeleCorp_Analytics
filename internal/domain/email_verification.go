package domain

import (
	"errors"
	"time"
)

var (
	ErrEmailRateLimited      = errors.New("try sending email again later")
	ErrEmailChallengeInvalid = errors.New("email verification is invalid or expired")
)

// EmailRegistration stores pending registration data until email confirmation.
type EmailRegistration struct {
	KeyHash          string        `json:"-" db:"key_hash"`
	Email            string        `json:"-" db:"email"`
	CodeMAC          string        `json:"-" db:"code_mac"`
	CompanyName      string        `json:"-" db:"company_name"`
	OwnerName        string        `json:"-" db:"owner_name"`
	Timezone         string        `json:"timezone" db:"timezone"`
	PasswordHash     string        `json:"-" db:"password_hash"`
	NoReplyThreshold time.Duration `json:"no_reply_threshold" db:"no_reply_threshold"`
	ExpiresAt        time.Time     `json:"expires_at" db:"expires_at"`
	ResendAt         time.Time     `json:"resend_at" db:"resend_at"`
	SessionExpiresAt time.Time     `json:"session_expires_at" db:"session_expires_at"`
	Attempts         int           `json:"attempts" db:"attempts"`
	ConsumedAt       *time.Time    `json:"consumed_at,omitempty" db:"consumed_at"`
}

// EmailInvitation binds one pending invitation to an existing employee.
type EmailInvitation struct {
	KeyHash    string     `json:"-" db:"key_hash"`
	Email      string     `json:"-" db:"email"`
	CompanyID  int64      `json:"company_id" db:"company_id"`
	EmployeeID int64      `json:"employee_id" db:"employee_id"`
	ExpiresAt  time.Time  `json:"expires_at" db:"expires_at"`
	SentAt     time.Time  `json:"sent_at" db:"sent_at"`
	ConsumedAt *time.Time `json:"consumed_at,omitempty" db:"consumed_at"`
}
