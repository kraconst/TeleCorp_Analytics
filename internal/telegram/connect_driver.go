package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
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
