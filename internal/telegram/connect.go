package telegram

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"sync"

	"github.com/gotd/td/session"
	"github.com/kraconst/GO_server/internal/config"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/requestid"
	"github.com/kraconst/GO_server/internal/usecase"
)

// ConnectManager runs interactive Telegram login attempts in process memory,
// keyed by (companyID, accountID), and logs out saved sessions. It implements
// usecase.TelegramConnector. Only one API replica is supported.
//
// Each attempt has one goroutine whose context derives from the root context
// given to NewConnectManager (not from an HTTP request) with a 5-minute
// deadline. Close cancels all attempts and waits for their goroutines; after
// Close, Start returns usecase.ErrTelegramUnavailable, while Status, Confirm,
// Cancel and LogOut keep working on the remaining state.
type ConnectManager struct {
	root       context.Context
	key        []byte
	accounts   usecase.TelegramAccountStateRepository
	enrollment usecase.TelegramEnrollmentRepository
	locks      *usecase.AccountLocks
	driver     loginDriver
	clock      connectClock
	settings   connectSettings

	wg       sync.WaitGroup
	mu       sync.Mutex
	closed   bool
	attempts map[usecase.SyncAccountRef]*connectAttempt
}

var _ usecase.TelegramConnector = (*ConnectManager)(nil)

// NewConnectManager creates the Telegram login manager. ctx is the application
// root context: attempts derive from it and stop when it is canceled. locks
// must be the AccountLocks shared with SyncUsecase so that activation never
// races a running sync. An unconfigured Telegram yields usecase.ErrTelegramUnavailable.
func NewConnectManager(ctx context.Context, cfg config.TelegramConfig, accounts usecase.TelegramAccountStateRepository, enrollment usecase.TelegramEnrollmentRepository, locks *usecase.AccountLocks) (*ConnectManager, error) {
	if !cfg.Configured() {
		return nil, usecase.ErrTelegramUnavailable
	}
	driver, err := newGotdLoginDriver(cfg)
	if err != nil {
		return nil, err
	}
	return newConnectManager(ctx, cfg.SessionKey, accounts, enrollment, locks, driver, systemClock{}, defaultConnectSettings())
}

func newConnectManager(ctx context.Context, key []byte, accounts usecase.TelegramAccountStateRepository, enrollment usecase.TelegramEnrollmentRepository, locks *usecase.AccountLocks, driver loginDriver, clock connectClock, settings connectSettings) (*ConnectManager, error) {
	if ctx == nil || isNilValue(accounts) || isNilValue(enrollment) || driver == nil || clock == nil {
		return nil, fmt.Errorf("%w: Telegram connect needs a root context and repositories", domain.ErrValidation)
	}
	if locks == nil {
		return nil, fmt.Errorf("%w: Telegram connect needs the shared account locks", domain.ErrValidation)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("%w: Telegram session encryption requires a 32-byte key", domain.ErrValidation)
	}
	return &ConnectManager{
		root: ctx, key: bytes.Clone(key), accounts: accounts, enrollment: enrollment, locks: locks,
		driver: driver, clock: clock, settings: settings,
		attempts: make(map[usecase.SyncAccountRef]*connectAttempt),
	}, nil
}

// isNilValue reports nil interfaces and typed nil pointers stored in them.
func isNilValue(v any) bool {
	if v == nil {
		return true
	}
	value := reflect.ValueOf(v)
	switch value.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.Interface:
		return value.IsNil()
	default:
		return false
	}
}

// Start begins a login attempt for an already validated account, or returns
// the current state when an attempt with the same mode is in progress. It
// waits up to 30 s for the first observable state (waiting_qr or
// code_required); on timeout the attempt is canceled and
// context.DeadlineExceeded is returned. An attempt that ends before its first
// state is returned as its terminal state with a nil error.
func (m *ConnectManager) Start(ctx context.Context, account domain.Account, mode domain.ConnectMode) (domain.ConnectState, error) {
	if !mode.Valid() {
		return domain.ConnectState{}, fmt.Errorf("%w: mode must be qr or phone", domain.ErrValidation)
	}
	if account.CompanyID <= 0 || account.ID <= 0 {
		return domain.ConnectState{}, fmt.Errorf("%w: invalid account", domain.ErrValidation)
	}
	if phoneDigits(account.Phone) == "" {
		return domain.ConnectState{}, fmt.Errorf("%w: account phone is required to connect Telegram", domain.ErrValidation)
	}
	ref := usecase.SyncAccountRef{CompanyID: account.CompanyID, AccountID: account.ID}
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return domain.ConnectState{}, usecase.ErrTelegramUnavailable
		}
		m.sweepLocked()
		if current := m.attempts[ref]; current != nil && !current.state.State.Terminal() {
			if current.mode == mode {
				m.mu.Unlock()
				return m.awaitFirstState(ctx, current, false)
			}
			current.cancel(errAttemptReplaced)
			m.mu.Unlock()
			select {
			case <-current.done:
				continue
			case <-ctx.Done():
				return domain.ConnectState{}, ctx.Err()
			}
		}
		if m.activeLocked() >= m.settings.maxAttempts {
			m.mu.Unlock()
			return domain.ConnectState{}, usecase.ErrConnectAttemptsLimit
		}
		attempt, err := m.newAttemptLocked(ref, account, mode, requestid.FromContext(ctx))
		if err != nil {
			m.mu.Unlock()
			return domain.ConnectState{}, err
		}
		m.mu.Unlock()
		return m.awaitFirstState(ctx, attempt, true)
	}
}

func (m *ConnectManager) newAttemptLocked(ref usecase.SyncAccountRef, account domain.Account, mode domain.ConnectMode, requestID string) (*connectAttempt, error) {
	storage, err := NewAccountSessionStorage(m.accounts, ref.CompanyID, ref.AccountID, m.key)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancelCause(m.root)
	attempt := &connectAttempt{
		ref: ref, mode: mode, account: account, storage: storage,
		ctx: ctx, cancel: cancel, done: make(chan struct{}), inputs: make(chan connectInput, 1),
		logger:    slog.Default().With("company_id", ref.CompanyID, "account_id", ref.AccountID, "mode", string(mode)),
		requestID: requestID,
		state:     domain.ConnectState{State: domain.ConnectStateIdle},
		changed:   make(chan struct{}),
	}
	m.attempts[ref] = attempt
	deadline := m.clock.AfterFunc(m.settings.attemptTimeout, func() { cancel(errAttemptTimeout) })
	m.wg.Add(1)
	go m.run(attempt, deadline)
	return attempt, nil
}

// awaitFirstState waits for the first published state. The owner (the Start
// call that created the attempt) cancels it when the wait fails.
func (m *ConnectManager) awaitFirstState(ctx context.Context, a *connectAttempt, owner bool) (domain.ConnectState, error) {
	timer := m.clock.NewTimer(m.settings.startWait)
	defer timer.Stop()
	for {
		m.mu.Lock()
		started, state, changed := a.started, cloneConnectState(a.state), a.changed
		m.mu.Unlock()
		if started {
			return state, nil
		}
		var failure error
		select {
		case <-changed:
			continue
		case <-timer.C():
			failure = context.DeadlineExceeded
		case <-ctx.Done():
			failure = ctx.Err()
		}
		if errors.Is(failure, context.DeadlineExceeded) {
			a.requestLogger(requestid.FromContext(ctx)).WarnContext(ctx, "telegram connect wait timed out", "phase", "initial_state")
		}
		if owner {
			a.cancel(errAttemptNoStart)
			<-a.done
		}
		return domain.ConnectState{}, failure
	}
}

// Status returns the attempt state and true, or idle and false when there is
// no attempt. Before the first observable state an attempt reports idle.
// Terminal states are kept for 2 minutes; the only side effect is removing
// expired entries.
func (m *ConnectManager) Status(companyID, accountID int64) (domain.ConnectState, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked()
	attempt := m.attempts[usecase.SyncAccountRef{CompanyID: companyID, AccountID: accountID}]
	if attempt == nil {
		return domain.ConnectState{State: domain.ConnectStateIdle}, false
	}
	return cloneConnectState(attempt.state), true
}

// Confirm submits a code (code_required) or 2FA password (2fa_required). Only
// one step may be in flight per attempt: a concurrent Confirm, or one sent
// while a timed-out step is still running, gets ErrConnectNoPendingStep. A
// password sent with the code is applied at once if 2FA becomes required. The
// result is awaited for up to 30 s, then context.DeadlineExceeded is returned
// and the attempt continues. Invalid input leaves the state unchanged and
// returns ErrConnectInvalidCode/ErrConnectInvalidPassword until the 5th
// failure, which ends the attempt with error/too_many_attempts (nil error).
func (m *ConnectManager) Confirm(ctx context.Context, companyID, accountID int64, code, password string) (domain.ConnectState, error) {
	ref := usecase.SyncAccountRef{CompanyID: companyID, AccountID: accountID}
	m.mu.Lock()
	m.sweepLocked()
	attempt := m.attempts[ref]
	if attempt == nil || attempt.stepBusy {
		m.mu.Unlock()
		return domain.ConnectState{}, usecase.ErrConnectNoPendingStep
	}
	switch attempt.state.State {
	case domain.ConnectStateCodeRequired:
		if code == "" {
			m.mu.Unlock()
			return domain.ConnectState{}, usecase.ErrConnectCodeRequired
		}
	case domain.ConnectState2FARequired:
		if password == "" {
			m.mu.Unlock()
			return domain.ConnectState{}, usecase.ErrConnectPasswordRequired
		}
	default:
		m.mu.Unlock()
		return domain.ConnectState{}, usecase.ErrConnectNoPendingStep
	}
	reply := make(chan connectStepResult, 1)
	attempt.stepBusy = true
	// stepBusy guarantees the one-slot buffer is empty, so this never blocks.
	requestID := requestid.FromContext(ctx)
	attempt.inputs <- connectInput{code: code, password: password, requestID: requestID, reply: reply}
	m.mu.Unlock()

	timer := m.clock.NewTimer(m.settings.stepWait)
	defer timer.Stop()
	select {
	case result := <-reply:
		return result.state, result.err
	case <-attempt.done:
		select {
		case result := <-reply:
			return result.state, result.err
		default:
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		return cloneConnectState(attempt.state), nil
	case <-timer.C():
		attempt.requestLogger(requestID).WarnContext(ctx, "telegram connect wait timed out", "phase", "confirm")
		return domain.ConnectState{}, context.DeadlineExceeded
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			attempt.requestLogger(requestID).WarnContext(ctx, "telegram connect wait timed out", "phase", "confirm")
		}
		return domain.ConnectState{}, ctx.Err()
	}
}

// Cancel stops a non-terminal attempt and waits for its goroutine; the
// canceled state is kept for 2 minutes. It is idempotent: a terminal attempt
// keeps and returns its state, and without an attempt it returns idle.
func (m *ConnectManager) Cancel(companyID, accountID int64) domain.ConnectState {
	ref := usecase.SyncAccountRef{CompanyID: companyID, AccountID: accountID}
	m.mu.Lock()
	m.sweepLocked()
	attempt := m.attempts[ref]
	if attempt == nil {
		m.mu.Unlock()
		return domain.ConnectState{State: domain.ConnectStateIdle}
	}
	if attempt.state.State.Terminal() {
		state := cloneConnectState(attempt.state)
		m.mu.Unlock()
		return state
	}
	attempt.cancel(errAttemptCanceled)
	m.mu.Unlock()
	<-attempt.done
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneConnectState(attempt.state)
}

// LogOut ends the account's saved session in Telegram without writing it
// back. It returns usecase.ErrTelegramSessionMissing (wrapped) when there is no
// saved session and a usecase.ErrTelegramSessionInvalid wrap when the session
// cannot be decrypted. The caller bounds ctx.
func (m *ConnectManager) LogOut(ctx context.Context, companyID, accountID int64) error {
	defer m.clearTerminal(usecase.SyncAccountRef{CompanyID: companyID, AccountID: accountID})
	storage, err := NewAccountSessionStorage(m.accounts, companyID, accountID, m.key)
	if err != nil {
		return err
	}
	raw, err := storage.LoadSession(ctx)
	switch {
	case errors.Is(err, session.ErrNotFound):
		return fmt.Errorf("%w: %w", usecase.ErrTelegramSessionMissing, err)
	case errors.Is(err, errUnreadableAccountSession):
		return fmt.Errorf("%w: %w", usecase.ErrTelegramSessionInvalid, err)
	case err != nil:
		return err
	}
	defer clear(raw)
	if err := m.driver.LogOutSaved(ctx, raw); err != nil {
		return fmt.Errorf("log out Telegram session: %w", err)
	}
	return nil
}

// Close cancels all attempts and waits for their goroutines. It is idempotent.
func (m *ConnectManager) Close() {
	m.mu.Lock()
	m.closed = true
	for _, attempt := range m.attempts {
		attempt.cancel(errManagerClosed)
	}
	m.mu.Unlock()
	m.wg.Wait()
}

// clearTerminal removes a cached terminal attempt so disconnecting an account
// immediately resets GET /accounts/:id/connect/status to idle.
func (m *ConnectManager) clearTerminal(ref usecase.SyncAccountRef) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if attempt := m.attempts[ref]; attempt != nil && attempt.state.State.Terminal() {
		delete(m.attempts, ref)
	}
}

// sweepLocked removes terminal attempts older than the retention period.
func (m *ConnectManager) sweepLocked() {
	now := m.clock.Now()
	for ref, attempt := range m.attempts {
		if attempt.state.State.Terminal() && now.Sub(attempt.endedAt) >= m.settings.retention {
			delete(m.attempts, ref)
		}
	}
}

func (m *ConnectManager) activeLocked() int {
	active := 0
	for _, attempt := range m.attempts {
		if !attempt.state.State.Terminal() {
			active++
		}
	}
	return active
}
