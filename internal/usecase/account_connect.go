package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

// DisconnectLogoutTimeout bounds the Telegram logout performed on disconnect.
const DisconnectLogoutTimeout = 15 * time.Second

// TelegramLogoutResult reports whether disconnect ended the session in Telegram.
type TelegramLogoutResult string

const (
	TelegramLogoutDone    TelegramLogoutResult = "done"
	TelegramLogoutFailed  TelegramLogoutResult = "failed"
	TelegramLogoutSkipped TelegramLogoutResult = "skipped"
)

// DisconnectStatusDisconnected is the only status of a successful disconnect.
const DisconnectStatusDisconnected = "disconnected"

// DisconnectResult is the response of a successful local disconnect.
// TelegramLogout "failed" marks partial success; LogoutError carries the cause
// for server-side logging only and is never serialized.
type DisconnectResult struct {
	Status         string               `json:"status"`
	TelegramLogout TelegramLogoutResult `json:"telegram_logout"`
	LogoutError    error                `json:"-"`
}

// AccountConnectUsecase connects and disconnects an account's Telegram session
// for the owner of its company (RFC 05, 2A).
type AccountConnectUsecase struct {
	repo      TelegramEnrollmentRepository
	connector TelegramConnector
	locks     *AccountLocks
}

// NewAccountConnectUsecase accepts a nil connector when Telegram is not
// configured: connect operations then return ErrTelegramUnavailable while
// Disconnect still works. A nil locks gets a private registry; share one with
// SyncUsecase to exclude disconnect during sync.
func NewAccountConnectUsecase(repo TelegramEnrollmentRepository, connector TelegramConnector, locks *AccountLocks) *AccountConnectUsecase {
	if isNilDependency(connector) {
		connector = nil
	}
	if locks == nil {
		locks = NewAccountLocks()
	}
	return &AccountConnectUsecase{repo: repo, connector: connector, locks: locks}
}

// Start begins (or idempotently resumes) a login attempt. An empty mode means QR.
func (u *AccountConnectUsecase) Start(ctx context.Context, companyID, accountID int64, mode domain.ConnectMode) (domain.ConnectState, error) {
	if mode == "" {
		mode = domain.ConnectModeQR
	}
	if !mode.Valid() {
		return domain.ConnectState{}, fmt.Errorf("%w: mode must be qr or phone", domain.ErrValidation)
	}
	account, err := u.loadAccount(ctx, companyID, accountID)
	if err != nil {
		return domain.ConnectState{}, err
	}
	if u.connector == nil {
		return domain.ConnectState{}, ErrTelegramUnavailable
	}
	switch account.Status {
	case domain.StatusConnecting, domain.StatusDisconnected, domain.StatusBanned:
	case domain.StatusActive:
		return domain.ConnectState{}, ErrAccountAlreadyConnected
	default:
		return domain.ConnectState{}, fmt.Errorf("%w: account status does not allow connecting", domain.ErrConflict)
	}
	return u.connector.Start(ctx, account, mode)
}

// Status returns the current attempt state, or idle when there is none.
func (u *AccountConnectUsecase) Status(ctx context.Context, companyID, accountID int64) (domain.ConnectState, error) {
	account, err := u.loadAccount(ctx, companyID, accountID)
	if err != nil {
		return domain.ConnectState{}, err
	}
	if u.connector == nil {
		return domain.ConnectState{}, ErrTelegramUnavailable
	}
	state, ok := u.connector.Status(companyID, accountID)
	if !ok {
		return domain.ConnectState{State: domain.ConnectStateIdle}, nil
	}
	if state.State == domain.ConnectStateActive && account.Status != domain.StatusActive {
		// Activation may have committed between the database and connector reads.
		account, err = u.loadAccount(ctx, companyID, accountID)
		if err != nil {
			return domain.ConnectState{}, err
		}
		if account.Status != domain.StatusActive {
			return domain.ConnectState{State: domain.ConnectStateIdle}, nil
		}
	}
	return state, nil
}

// Confirm submits a login code or 2FA password to the pending step. The inputs
// are secrets and must never be logged.
func (u *AccountConnectUsecase) Confirm(ctx context.Context, companyID, accountID int64, code, password string) (domain.ConnectState, error) {
	if _, err := u.loadAccount(ctx, companyID, accountID); err != nil {
		return domain.ConnectState{}, err
	}
	if u.connector == nil {
		return domain.ConnectState{}, ErrTelegramUnavailable
	}
	return u.connector.Confirm(ctx, companyID, accountID, strings.TrimSpace(code), strings.TrimSpace(password))
}

// Cancel stops a pending attempt; it is idempotent.
func (u *AccountConnectUsecase) Cancel(ctx context.Context, companyID, accountID int64) error {
	if _, err := u.loadAccount(ctx, companyID, accountID); err != nil {
		return err
	}
	if u.connector == nil {
		return ErrTelegramUnavailable
	}
	u.connector.Cancel(companyID, accountID)
	return nil
}

// Disconnect cancels a pending attempt, takes the account lock (ErrAccountSyncRunning
// while a sync holds it), logs the session out of Telegram best effort and then
// clears it locally. A logout failure does not prevent the local disconnect.
func (u *AccountConnectUsecase) Disconnect(ctx context.Context, companyID, accountID int64) (DisconnectResult, error) {
	if _, err := u.loadAccount(ctx, companyID, accountID); err != nil {
		return DisconnectResult{}, err
	}
	if u.connector != nil {
		u.connector.Cancel(companyID, accountID)
	}
	ref := SyncAccountRef{CompanyID: companyID, AccountID: accountID}
	if !u.locks.TryLock(ref) {
		return DisconnectResult{}, ErrAccountSyncRunning
	}
	defer u.locks.Unlock(ref)

	result := DisconnectResult{Status: DisconnectStatusDisconnected, TelegramLogout: TelegramLogoutSkipped}
	if u.connector != nil {
		result.TelegramLogout, result.LogoutError = u.logOut(ctx, companyID, accountID)
	}
	if err := u.repo.Disconnect(ctx, companyID, accountID); err != nil {
		return DisconnectResult{}, fmt.Errorf("disconnect account: %w", err)
	}
	return result, nil
}

func (u *AccountConnectUsecase) logOut(ctx context.Context, companyID, accountID int64) (TelegramLogoutResult, error) {
	logoutCtx, cancel := context.WithTimeout(ctx, DisconnectLogoutTimeout)
	defer cancel()
	err := u.connector.LogOut(logoutCtx, companyID, accountID)
	switch {
	case err == nil:
		return TelegramLogoutDone, nil
	case errors.Is(err, ErrTelegramSessionMissing):
		return TelegramLogoutSkipped, nil
	default:
		return TelegramLogoutFailed, err
	}
}

// loadAccount validates IDs, requires the company owner and loads the account
// strictly by (companyID, accountID).
func (u *AccountConnectUsecase) loadAccount(ctx context.Context, companyID, accountID int64) (domain.Account, error) {
	if companyID <= 0 {
		return domain.Account{}, fmt.Errorf("%w: invalid company_id", domain.ErrValidation)
	}
	if accountID <= 0 {
		return domain.Account{}, fmt.Errorf("%w: invalid account id", domain.ErrValidation)
	}
	if err := requireOwner(ctx, companyID); err != nil {
		return domain.Account{}, err
	}
	if u == nil || isNilDependency(u.repo) {
		return domain.Account{}, errors.New("telegram enrollment repository is not configured")
	}
	account, err := u.repo.LoadTelegramEnrollment(ctx, companyID, accountID)
	if err != nil {
		return domain.Account{}, err
	}
	if account.CompanyID != companyID || account.ID != accountID {
		return domain.Account{}, fmt.Errorf("%w: account not found", domain.ErrNotFound)
	}
	return account, nil
}
