package domain

import (
	"context"
	"time"
)

// APIToken — персональный read-only токен пользователя для MCP. Сам секрет не
// хранится: TokenHash содержит его SHA-256 и никогда не попадает в JSON.
type APIToken struct {
	ID         int64      `json:"id" db:"id"`
	CompanyID  int64      `json:"-" db:"company_id"`
	UserID     int64      `json:"user_id" db:"user_id"`
	Name       string     `json:"name" db:"name"`
	TokenHash  string     `json:"-" db:"token_hash"`
	ExpiresAt  time.Time  `json:"expires_at" db:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at" db:"last_used_at"`
	RevokedAt  *time.Time `json:"revoked_at" db:"revoked_at"`
	CreatedAt  time.Time  `json:"created_at" db:"created_at"`
}

// APITokenIdentity — токен, найденный по хешу, вместе с актуальными данными его
// владельца. Наличие значения не означает, что доступ разрешён: срок, отзыв,
// компанию, роль и активность сотрудника проверяет usecase.
type APITokenIdentity struct {
	TokenID    int64      `json:"-" db:"token_id"`
	CompanyID  int64      `json:"-" db:"company_id"`
	UserID     int64      `json:"-" db:"user_id"`
	ExpiresAt  time.Time  `json:"-" db:"expires_at"`
	RevokedAt  *time.Time `json:"-" db:"revoked_at"`
	LastUsedAt *time.Time `json:"-" db:"last_used_at"`

	// UserCompanyID — текущая компания пользователя; CompanyID выше взят из токена.
	UserCompanyID int64    `json:"-" db:"user_company_id"`
	Role          UserRole `json:"-" db:"role"`
	EmployeeID    *int64   `json:"-" db:"employee_id"`
	// EmployeeActive равен nil, если у пользователя нет сотрудника в его компании.
	EmployeeActive *bool `json:"-" db:"employee_active"`
}

type apiTokenIDKey struct{}

// WithAPITokenID помечает контекст API-токеном, по которому выполняется запрос,
// для журнала доступа.
func WithAPITokenID(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, apiTokenIDKey{}, id)
}

// APITokenIDFrom возвращает ID API-токена запроса; неположительный ID считается
// отсутствующим.
func APITokenIDFrom(ctx context.Context) (int64, bool) {
	id, _ := ctx.Value(apiTokenIDKey{}).(int64)
	if id <= 0 {
		return 0, false
	}
	return id, true
}
