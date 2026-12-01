package domain

import "time"

// ConnectMode — способ входа в Telegram при подключении аккаунта.
type ConnectMode string

const (
	ConnectModeQR    ConnectMode = "qr"
	ConnectModePhone ConnectMode = "phone"
)

// Valid сообщает, является ли режим одним из поддерживаемых.
func (m ConnectMode) Valid() bool {
	return m == ConnectModeQR || m == ConnectModePhone
}

// ConnectStateName — состояние попытки подключения Telegram-аккаунта.
type ConnectStateName string

const (
	// ConnectStateIdle — попытки нет (или терминальное состояние уже удалено из реестра).
	ConnectStateIdle         ConnectStateName = "idle"
	ConnectStateWaitingQR    ConnectStateName = "waiting_qr"
	ConnectStateCodeRequired ConnectStateName = "code_required"
	ConnectState2FARequired  ConnectStateName = "2fa_required"
	ConnectStateActive       ConnectStateName = "active"
	ConnectStateError        ConnectStateName = "error"
	ConnectStateCanceled     ConnectStateName = "canceled"
)

// Terminal сообщает, завершена ли попытка (active, error, canceled).
func (s ConnectStateName) Terminal() bool {
	switch s {
	case ConnectStateActive, ConnectStateError, ConnectStateCanceled:
		return true
	default:
		return false
	}
}

// Стабильные машинные коды поля ConnectState.Error.
const (
	ConnectErrorTimeout             = "timeout"
	ConnectErrorProfileMismatch     = "profile_mismatch"
	ConnectErrorAccountChanged      = "account_changed"
	ConnectErrorPhoneCodeExpired    = "phone_code_expired"
	ConnectErrorTooManyAttempts     = "too_many_attempts"
	ConnectErrorFloodWait           = "flood_wait"
	ConnectErrorTelegramUnavailable = "telegram_unavailable"
	ConnectErrorInternal            = "internal"
)

// ConnectState — наблюдаемое состояние попытки подключения.
// QRURL и ExpiresAt заполняются только в waiting_qr, Error — только в error,
// RetryAfter (секунды) — только при Error == "flood_wait".
type ConnectState struct {
	State      ConnectStateName `json:"state"`
	QRURL      string           `json:"qr_url,omitempty"`
	ExpiresAt  *time.Time       `json:"expires_at,omitempty"`
	Error      string           `json:"error,omitempty"`
	RetryAfter int              `json:"retry_after,omitempty"`
}
