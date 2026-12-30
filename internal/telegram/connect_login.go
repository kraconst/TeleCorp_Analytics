package telegram

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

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
