package telegram

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"reflect"
	"sync"
	"time"

	"github.com/gotd/td/session"
	"github.com/kraconst/GO_server/internal/config"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/requestid"
	"github.com/kraconst/GO_server/internal/usecase"
)

// Limits and timeouts of interactive Telegram login (RFC 05, 2A).
const (
	// connectAttemptTimeout bounds one login attempt from Start to its result.
	connectAttemptTimeout = 5 * time.Minute
	// connectStartWait bounds how long Start waits for the first observable state.
	connectStartWait = 30 * time.Second
	// connectStepWait bounds how long Confirm waits for the result of its step.
	connectStepWait = 30 * time.Second
	// connectTerminalRetention keeps a finished attempt visible to Status.
	connectTerminalRetention = 2 * time.Minute
	// connectMismatchLogoutTimeout bounds the logout of a foreign Telegram profile.
	connectMismatchLogoutTimeout = 10 * time.Second
	// connectLockPoll is the retry interval for the shared account lock before activation.
	connectLockPoll = 200 * time.Millisecond
	// connectMaxFailures ends an attempt after this many invalid codes or passwords.
	connectMaxFailures = 5
	// connectMaxAttempts limits concurrent non-terminal attempts in the process.
	connectMaxAttempts = 32
)

// Normalized login step errors. The gotd driver maps Telegram RPC errors to
// them so the state machine does not depend on gotd error types.
var (
	errLoginPasswordNeeded  = errors.New("telegram login: 2FA password required")
	errLoginInvalidCode     = errors.New("telegram login: invalid code")
	errLoginInvalidPassword = errors.New("telegram login: invalid password")
	errLoginCodeExpired     = errors.New("telegram login: code expired")
	errLoginUnavailable     = errors.New("telegram login: Telegram is unreachable")
)

// loginFloodWaitError reports FLOOD_WAIT_N from Telegram.
type loginFloodWaitError struct {
	wait  time.Duration
	cause error
}

func (e *loginFloodWaitError) Error() string {
	return fmt.Sprintf("telegram login: flood wait %s", e.wait)
}

func (e *loginFloodWaitError) Unwrap() error { return e.cause }

// Causes of attempt context cancellation.
var (
	errAttemptTimeout  = errors.New("telegram connect attempt timed out")
	errAttemptCanceled = errors.New("telegram connect attempt canceled")
	errAttemptReplaced = errors.New("telegram connect attempt replaced by another mode")
	errAttemptNoStart  = errors.New("telegram connect attempt produced no state in time")
	errManagerClosed   = errors.New("telegram connect manager closed")
)

// loginSession is one live, initially unauthorized Telegram connection. All
// methods are called from the attempt goroutine inside loginDriver.Login and
// return the normalized errors above (wrapping the original cause).
type loginSession interface {
	// QR runs QR login, calling show for every (re-)issued token, and returns
	// nil once authorized or errLoginPasswordNeeded when 2FA is required.
	QR(ctx context.Context, show func(url string, expires time.Time)) error
	// SendCode sends a login code to phone and returns the code hash.
	SendCode(ctx context.Context, phone string) (string, error)
	// SignIn returns errLoginPasswordNeeded when 2FA is required.
	SignIn(ctx context.Context, phone, code, hash string) error
	// Password completes 2FA; the slice is not retained.
	Password(ctx context.Context, password []byte) error
	// Self returns the authorized user's Telegram ID and phone.
	Self(ctx context.Context) (int64, string, error)
	// Session exports the authorized session bytes; the caller zeroes them.
	Session(ctx context.Context) ([]byte, error)
	// LogOut ends the authorization of this connection in Telegram.
	LogOut(ctx context.Context) error
}

// loginDriver opens Telegram connections; the gotd implementation lives in
// connect_gotd.go, tests use a fake.
type loginDriver interface {
	// Login opens a new unauthorized connection and runs fn while it is alive.
	Login(ctx context.Context, logger *slog.Logger, fn func(context.Context, loginSession) error) error
	// LogOutSaved restores a decrypted saved session and calls auth.logOut;
	// it never writes the session back.
	LogOutSaved(ctx context.Context, raw []byte) error
}

// connectTimer is a stoppable timer of connectClock.
type connectTimer interface {
	C() <-chan time.Time
	Stop() bool
}

// connectClock abstracts time so retention and timeouts are testable.
type connectClock interface {
	Now() time.Time
	NewTimer(d time.Duration) connectTimer
	AfterFunc(d time.Duration, f func()) connectTimer
}

type systemClock struct{}

type systemTimer struct{ t *time.Timer }

func (systemClock) Now() time.Time { return time.Now() }

func (systemClock) NewTimer(d time.Duration) connectTimer { return systemTimer{t: time.NewTimer(d)} }

func (systemClock) AfterFunc(d time.Duration, f func()) connectTimer {
	return systemTimer{t: time.AfterFunc(d, f)}
}

func (t systemTimer) C() <-chan time.Time { return t.t.C }
func (t systemTimer) Stop() bool          { return t.t.Stop() }

// connectSettings holds the durations and limits; tests may shorten them.
type connectSettings struct {
	attemptTimeout time.Duration
	startWait      time.Duration
	stepWait       time.Duration
	retention      time.Duration
	lockPoll       time.Duration
	maxFailures    int
	maxAttempts    int
}

func defaultConnectSettings() connectSettings {
	return connectSettings{
		attemptTimeout: connectAttemptTimeout,
		startWait:      connectStartWait,
		stepWait:       connectStepWait,
		retention:      connectTerminalRetention,
		lockPoll:       connectLockPoll,
		maxFailures:    connectMaxFailures,
		maxAttempts:    connectMaxAttempts,
	}
}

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

// connectAttempt is one login attempt. Fields below mu are guarded by
// ConnectManager.mu; state is written only by the attempt goroutine.
type connectAttempt struct {
	ref       usecase.SyncAccountRef
	mode      domain.ConnectMode
	account   domain.Account
	storage   *AccountSessionStorage
	ctx       context.Context
	cancel    context.CancelCauseFunc
	done      chan struct{}
	inputs    chan connectInput
	logger    *slog.Logger
	requestID string

	// guarded by ConnectManager.mu
	state    domain.ConnectState
	started  bool // a first observable state was published
	endedAt  time.Time
	changed  chan struct{}
	failures int
	stepBusy bool
	pending  *connectInput
}

type connectInput struct {
	code      string
	password  string
	requestID string
	reply     chan connectStepResult
}

func (a *connectAttempt) requestLogger(id string) *slog.Logger {
	if id != "" && a.requestID != "" && id != a.requestID {
		return a.logger.With("request_id", id, "connect_request_id", a.requestID)
	}
	if id == "" {
		id = a.requestID
	}
	if id != "" {
		return a.logger.With("request_id", id)
	}
	return a.logger
}

type connectStepResult struct {
	state domain.ConnectState
	err   error
}

// connectOutcome is a terminal result decided inside the login callback.
type connectOutcome struct {
	state domain.ConnectStateName
	code  string
}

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

// run is the single goroutine of an attempt.
func (m *ConnectManager) run(a *connectAttempt, deadline connectTimer) {
	defer m.wg.Done()
	defer close(a.done)
	defer deadline.Stop()
	defer a.cancel(nil)

	var outcome connectOutcome
	err := m.driver.Login(a.ctx, a.requestLogger(""), func(ctx context.Context, s loginSession) error {
		var err error
		outcome, err = m.login(ctx, a, s)
		return err
	})
	m.finish(a, outcome, err)
}

func (m *ConnectManager) login(ctx context.Context, a *connectAttempt, s loginSession) (connectOutcome, error) {
	logger := a.requestLogger("")
	if a.mode == domain.ConnectModeQR {
		logConnectPhase(ctx, logger, "qr_token", "started")
		err := s.QR(ctx, func(url string, expires time.Time) {
			logConnectPhase(ctx, logger, "qr_token", "ready")
			expires = expires.UTC()
			m.publish(a, domain.ConnectState{State: domain.ConnectStateWaitingQR, QRURL: url, ExpiresAt: &expires})
		})
		if errors.Is(err, errLoginPasswordNeeded) {
			m.publish(a, domain.ConnectState{State: domain.ConnectState2FARequired})
			if outcome, err := m.awaitPassword(ctx, a, s); err != nil || outcome.state != "" {
				return outcome, err
			}
		} else if err != nil {
			return connectOutcome{}, err
		}
		return m.activate(ctx, a, s)
	}

	phone := phoneDigits(a.account.Phone)
	logConnectPhase(ctx, logger, "send_code", "started")
	hash, err := s.SendCode(ctx, phone)
	logConnectPhase(ctx, logger, "send_code", connectPhaseResult(err))
	if err != nil {
		return connectOutcome{}, err
	}
	m.publish(a, domain.ConnectState{State: domain.ConnectStateCodeRequired})
	for {
		input, err := m.awaitInput(ctx, a)
		if err != nil {
			return connectOutcome{}, err
		}
		stepLogger := a.requestLogger(input.requestID)
		logConnectPhase(ctx, stepLogger, "sign_in", "started")
		err = s.SignIn(ctx, phone, input.code, hash)
		logConnectPhase(ctx, stepLogger, "sign_in", connectPhaseResult(err))
		switch {
		case err == nil:
			return m.activate(ctx, a, s)
		case errors.Is(err, errLoginInvalidCode):
			if outcome, limited := m.inputFailed(a, usecase.ErrConnectInvalidCode); limited {
				return outcome, nil
			}
			continue
		case !errors.Is(err, errLoginPasswordNeeded):
			return connectOutcome{}, err
		}
		if input.password != "" {
			err := passwordStep(ctx, a, s, input)
			switch {
			case err == nil:
				return m.activate(ctx, a, s)
			case errors.Is(err, errLoginInvalidPassword):
				m.publishQuiet(a, domain.ConnectState{State: domain.ConnectState2FARequired})
				if outcome, limited := m.inputFailed(a, usecase.ErrConnectInvalidPassword); limited {
					return outcome, nil
				}
			default:
				return connectOutcome{}, err
			}
		} else {
			m.publish(a, domain.ConnectState{State: domain.ConnectState2FARequired})
		}
		if outcome, err := m.awaitPassword(ctx, a, s); err != nil || outcome.state != "" {
			return outcome, err
		}
		return m.activate(ctx, a, s)
	}
}

// awaitPassword handles 2fa_required until the password is accepted (zero
// outcome, nil error), the failure limit is reached or the step fails.
func (m *ConnectManager) awaitPassword(ctx context.Context, a *connectAttempt, s loginSession) (connectOutcome, error) {
	for {
		input, err := m.awaitInput(ctx, a)
		if err != nil {
			return connectOutcome{}, err
		}
		err = passwordStep(ctx, a, s, input)
		switch {
		case err == nil:
			return connectOutcome{}, nil
		case errors.Is(err, errLoginInvalidPassword):
			if outcome, limited := m.inputFailed(a, usecase.ErrConnectInvalidPassword); limited {
				return outcome, nil
			}
		default:
			return connectOutcome{}, err
		}
	}
}

func passwordStep(ctx context.Context, a *connectAttempt, s loginSession, input connectInput) error {
	secret := []byte(input.password)
	defer clear(secret)
	logger := a.requestLogger(input.requestID)
	logConnectPhase(ctx, logger, "verify_2fa", "started")
	err := s.Password(ctx, secret)
	logConnectPhase(ctx, logger, "verify_2fa", connectPhaseResult(err))
	return err
}

func (m *ConnectManager) awaitInput(ctx context.Context, a *connectAttempt) (connectInput, error) {
	select {
	case input := <-a.inputs:
		m.mu.Lock()
		a.pending = &input
		m.mu.Unlock()
		return input, nil
	case <-ctx.Done():
		return connectInput{}, ctx.Err()
	}
}

// inputFailed counts an invalid code or password. Below the limit it answers
// the pending Confirm with cause; at the limit it returns the terminal outcome.
func (m *ConnectManager) inputFailed(a *connectAttempt, cause error) (connectOutcome, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a.failures++
	if a.failures >= m.settings.maxFailures {
		return connectOutcome{state: domain.ConnectStateError, code: domain.ConnectErrorTooManyAttempts}, true
	}
	m.respondLocked(a, cause)
	return connectOutcome{}, false
}

// activate verifies the Telegram identity and stores the sealed session under
// the shared account lock.
func (m *ConnectManager) activate(ctx context.Context, a *connectAttempt, s loginSession) (connectOutcome, error) {
	userID, phone, err := s.Self(ctx)
	if err != nil {
		return connectOutcome{}, fmt.Errorf("get own Telegram profile: %w", err)
	}
	if !matchesEnrollmentIdentity(a.account, userID, phone) {
		logoutCtx, cancel := context.WithTimeout(ctx, connectMismatchLogoutTimeout)
		if err := s.LogOut(logoutCtx); err != nil {
			a.requestLogger("").WarnContext(ctx, "telegram connect: logout of a foreign profile failed",
				"result", connectPhaseResult(err))
		}
		cancel()
		return connectOutcome{state: domain.ConnectStateError, code: domain.ConnectErrorProfileMismatch}, nil
	}
	data, err := s.Session(ctx)
	if err != nil {
		return connectOutcome{}, fmt.Errorf("export Telegram session: %w", err)
	}
	sealed, err := a.storage.seal(data)
	clear(data)
	if err != nil {
		return connectOutcome{}, err
	}
	if !m.acquireLock(ctx, a.ref) {
		if errors.Is(context.Cause(ctx), errAttemptTimeout) {
			return connectOutcome{state: domain.ConnectStateError, code: domain.ConnectErrorAccountChanged}, nil
		}
		return connectOutcome{}, ctx.Err()
	}
	err = m.enrollment.ActivateTelegramSession(ctx, a.account, userID, sealed)
	m.locks.Unlock(a.ref)
	switch {
	case err == nil:
		return connectOutcome{state: domain.ConnectStateActive}, nil
	case errors.Is(err, domain.ErrConflict):
		return connectOutcome{state: domain.ConnectStateError, code: domain.ConnectErrorAccountChanged}, nil
	default:
		return connectOutcome{}, fmt.Errorf("activate Telegram session: %w", err)
	}
}

// acquireLock polls the shared account lock until it is free or ctx ends.
func (m *ConnectManager) acquireLock(ctx context.Context, ref usecase.SyncAccountRef) bool {
	for {
		if ctx.Err() != nil {
			return false
		}
		if m.locks.TryLock(ref) {
			return true
		}
		timer := m.clock.NewTimer(m.settings.lockPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C():
		}
	}
}

// publish sets a new non-terminal state and answers a pending Confirm with it.
func (m *ConnectManager) publish(a *connectAttempt, state domain.ConnectState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setStateLocked(a, state)
	m.respondLocked(a, nil)
}

// publishQuiet sets a state without answering the pending Confirm.
func (m *ConnectManager) publishQuiet(a *connectAttempt, state domain.ConnectState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setStateLocked(a, state)
}

func (m *ConnectManager) setStateLocked(a *connectAttempt, state domain.ConnectState) {
	a.state = state
	a.started = true
	if state.State.Terminal() {
		a.endedAt = m.clock.Now()
	}
	close(a.changed)
	a.changed = make(chan struct{})
}

func (m *ConnectManager) respondLocked(a *connectAttempt, err error) {
	if a.pending == nil {
		return
	}
	a.pending.reply <- connectStepResult{state: cloneConnectState(a.state), err: err}
	a.pending = nil
	a.stepBusy = false
}

// finish publishes the terminal state of the attempt.
func (m *ConnectManager) finish(a *connectAttempt, outcome connectOutcome, err error) {
	state := domain.ConnectState{State: outcome.state, Error: outcome.code}
	if outcome.state == "" {
		state = m.failureState(a, err)
	}
	if state.State == domain.ConnectStateError {
		a.requestLogger("").WarnContext(a.ctx, "telegram connect attempt failed", "error_code", state.Error)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setStateLocked(a, state)
	m.respondLocked(a, nil)
	// An input queued after the attempt stopped is answered by Confirm via done.
	select {
	case <-a.inputs:
	default:
	}
	a.stepBusy = false
}

func (m *ConnectManager) failureState(a *connectAttempt, err error) domain.ConnectState {
	if a.ctx.Err() != nil {
		if errors.Is(context.Cause(a.ctx), errAttemptTimeout) {
			return domain.ConnectState{State: domain.ConnectStateError, Error: domain.ConnectErrorTimeout}
		}
		return domain.ConnectState{State: domain.ConnectStateCanceled}
	}
	var flood *loginFloodWaitError
	switch {
	case errors.As(err, &flood):
		return domain.ConnectState{State: domain.ConnectStateError, Error: domain.ConnectErrorFloodWait, RetryAfter: retryAfterSeconds(flood.wait)}
	case errors.Is(err, errLoginCodeExpired):
		return domain.ConnectState{State: domain.ConnectStateError, Error: domain.ConnectErrorPhoneCodeExpired}
	case errors.Is(err, errLoginUnavailable):
		return domain.ConnectState{State: domain.ConnectStateError, Error: domain.ConnectErrorTelegramUnavailable}
	default:
		return domain.ConnectState{State: domain.ConnectStateError, Error: domain.ConnectErrorInternal}
	}
}

func retryAfterSeconds(wait time.Duration) int {
	seconds := math.Ceil(wait.Seconds())
	switch {
	case seconds < 1:
		return 1
	case seconds > math.MaxInt32:
		return math.MaxInt32
	default:
		return int(seconds)
	}
}

// cloneConnectState returns a copy that does not alias ExpiresAt and keeps
// each field only in the state that allows it.
func cloneConnectState(state domain.ConnectState) domain.ConnectState {
	out := domain.ConnectState{State: state.State}
	switch state.State {
	case domain.ConnectStateWaitingQR:
		out.QRURL = state.QRURL
		if state.ExpiresAt != nil {
			expires := *state.ExpiresAt
			out.ExpiresAt = &expires
		}
	case domain.ConnectStateError:
		out.Error = state.Error
		if state.Error == domain.ConnectErrorFloodWait {
			out.RetryAfter = state.RetryAfter
		}
	}
	return out
}

func logConnectPhase(ctx context.Context, logger *slog.Logger, phase, result string) {
	logger.InfoContext(ctx, "telegram connect phase", "phase", phase, "result", result)
}

func connectPhaseResult(err error) string {
	var timeout interface{ Timeout() bool }
	switch {
	case err == nil:
		return "ready"
	case errors.Is(err, errLoginPasswordNeeded):
		return "2fa_required"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "failed"
	}
}
