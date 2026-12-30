package telegram

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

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
