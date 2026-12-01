package domain

import "time"

// DefaultNoReplyThreshold — порог ожидания ответа по умолчанию из ТЗ.
const DefaultNoReplyThreshold = 2 * time.Hour

// Company — компания-клиент; Timezone хранит имя зоны IANA, например Europe/Moscow.
// NoReplyThreshold задаётся как time.Duration, при JSON-кодировании — в наносекундах.
type Company struct {
	ID               int64         `json:"id" db:"id"`
	Name             string        `json:"name" db:"name"`
	Timezone         string        `json:"timezone" db:"timezone"`
	NoReplyThreshold time.Duration `json:"no_reply_threshold" db:"no_reply_threshold"`
	CreatedAt        time.Time     `json:"created_at" db:"created_at"`
}

// CompanyPatch задаёт поля частичного обновления настроек компании (PATCH /companies/:id).
type CompanyPatch struct {
	Name             *string        `json:"name,omitempty"`
	Timezone         *string        `json:"timezone,omitempty"`
	NoReplyThreshold *time.Duration `json:"no_reply_threshold,omitempty"`
}
