package telegram

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tgerr"
	"github.com/kraconst/GO_server/internal/config"
	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/requestid"
	"github.com/kraconst/GO_server/internal/usecase"
)

// --- fake clock ---

type connectFakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*connectFakeTimer
}

type connectFakeTimer struct {
	clock  *connectFakeClock
	at     time.Time
	d      time.Duration
	ch     chan time.Time
	fn     func()
	active bool
}

func newConnectFakeClock() *connectFakeClock {
	return &connectFakeClock{now: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
}

func (c *connectFakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *connectFakeClock) NewTimer(d time.Duration) connectTimer { return c.add(d, nil) }

func (c *connectFakeClock) AfterFunc(d time.Duration, f func()) connectTimer { return c.add(d, f) }

func (c *connectFakeClock) add(d time.Duration, fn func()) *connectFakeTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &connectFakeTimer{clock: c, at: c.now.Add(d), d: d, ch: make(chan time.Time, 1), fn: fn, active: true}
	active := c.timers[:0]
	for _, other := range c.timers {
		if other.active {
			active = append(active, other)
		}
	}
	c.timers = append(active, t)
	return t
}

func (t *connectFakeTimer) C() <-chan time.Time { return t.ch }

func (t *connectFakeTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	was := t.active
	t.active = false
	return was
}

// Advance moves time forward and fires due timers in deadline order.
func (c *connectFakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	now := c.now
	var due []*connectFakeTimer
	for _, t := range c.timers {
		if t.active && !t.at.After(now) {
			t.active = false
			due = append(due, t)
		}
	}
	c.mu.Unlock()
	sort.SliceStable(due, func(i, j int) bool { return due[i].at.Before(due[j].at) })
	for _, t := range due {
		if t.fn != nil {
			t.fn()
		} else {
			t.ch <- now
		}
	}
}

// waitTimer blocks until an active timer created with duration d exists.
func (c *connectFakeClock) waitTimer(t *testing.T, d time.Duration) {
	t.Helper()
	eventually(t, fmt.Sprintf("an active %s timer", d), func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, timer := range c.timers {
			if timer.active && timer.d == d {
				return true
			}
		}
		return false
	})
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// --- fake login driver ---

const (
	testSelfID    = int64(777)
	testGoodCode  = "12345"
	testGoodPass  = "secret-pass"
	testQRURL     = "tg://login?token=QR-ONE"
	testQRURL2    = "tg://login?token=QR-TWO"
	testPhone     = "+7 900 000-12-34"
	testSelfPhone = "79000001234"
)

var testSessionData = []byte("fake gotd session bytes")

type fakeLoginSession struct {
	qr        func(ctx context.Context, show func(string, time.Time)) error
	sendCode  func(ctx context.Context, phone string) (string, error)
	signIn    func(ctx context.Context, phone, code, hash string) error
	password  func(ctx context.Context, password string) error
	selfPhone string

	mu        sync.Mutex
	phones    []string
	passwords int
	logouts   int
}

func (s *fakeLoginSession) QR(ctx context.Context, show func(string, time.Time)) error {
	if s.qr != nil {
		return s.qr(ctx, show)
	}
	show(testQRURL, time.Now().Add(30*time.Second))
	return nil
}

func (s *fakeLoginSession) SendCode(ctx context.Context, phone string) (string, error) {
	s.mu.Lock()
	s.phones = append(s.phones, phone)
	s.mu.Unlock()
	if s.sendCode != nil {
		return s.sendCode(ctx, phone)
	}
	return "code-hash", nil
}

func (s *fakeLoginSession) SignIn(ctx context.Context, phone, code, hash string) error {
	if s.signIn != nil {
		return s.signIn(ctx, phone, code, hash)
	}
	if code != testGoodCode || hash != "code-hash" || phone != testSelfPhone {
		return errLoginInvalidCode
	}
	return nil
}

func (s *fakeLoginSession) Password(ctx context.Context, password []byte) error {
	s.mu.Lock()
	s.passwords++
	s.mu.Unlock()
	if s.password != nil {
		return s.password(ctx, string(password))
	}
	if string(password) != testGoodPass {
		return errLoginInvalidPassword
	}
	return nil
}

func (s *fakeLoginSession) Self(context.Context) (int64, string, error) {
	phone := s.selfPhone
	if phone == "" {
		phone = testSelfPhone
	}
	return testSelfID, phone, nil
}

func (s *fakeLoginSession) Session(context.Context) ([]byte, error) {
	return bytes.Clone(testSessionData), nil
}

func (s *fakeLoginSession) LogOut(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logouts++
	return nil
}

func (s *fakeLoginSession) counts() (phones []string, passwords, logouts int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.phones...), s.passwords, s.logouts
}

type fakeLoginDriver struct {
	mu        sync.Mutex
	factory   func() *fakeLoginSession
	sessions  []*fakeLoginSession
	saved     [][]byte
	logoutErr error
}

func (d *fakeLoginDriver) Login(ctx context.Context, _ *slog.Logger, fn func(context.Context, loginSession) error) error {
	d.mu.Lock()
	s := &fakeLoginSession{}
	if d.factory != nil {
		s = d.factory()
	}
	d.sessions = append(d.sessions, s)
	d.mu.Unlock()
	return fn(ctx, s)
}

func (d *fakeLoginDriver) LogOutSaved(_ context.Context, raw []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.saved = append(d.saved, bytes.Clone(raw))
	return d.logoutErr
}

func (d *fakeLoginDriver) logins() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.sessions)
}

func (d *fakeLoginDriver) session(i int) *fakeLoginSession {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sessions[i]
}

// --- fake repositories ---

type connectAccountsStub struct {
	usecase.TelegramAccountStateRepository
	mu      sync.Mutex
	value   []byte
	loadErr error
}

func (s *connectAccountsStub) LoadSession(context.Context, int64, int64) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return bytes.Clone(s.value), s.loadErr
}

func (s *connectAccountsStub) UpdateSession(_ context.Context, _, _ int64, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.value = bytes.Clone(data)
	return nil
}

type activateCall struct {
	account    domain.Account
	userID     int64
	ciphertext []byte
}

type connectEnrollmentStub struct {
	usecase.TelegramEnrollmentRepository
	mu    sync.Mutex
	err   error
	calls []activateCall
}

func (s *connectEnrollmentStub) ActivateTelegramSession(_ context.Context, account domain.Account, userID int64, ciphertext []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, activateCall{account: account, userID: userID, ciphertext: bytes.Clone(ciphertext)})
	return s.err
}

func (s *connectEnrollmentStub) activations() []activateCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]activateCall(nil), s.calls...)
}

// --- fixture ---

type connectFixture struct {
	m          *ConnectManager
	clock      *connectFakeClock
	driver     *fakeLoginDriver
	accounts   *connectAccountsStub
	enrollment *connectEnrollmentStub
	locks      *usecase.AccountLocks
	key        []byte
}

func newConnectFixture(t *testing.T, factory func() *fakeLoginSession) *connectFixture {
	t.Helper()
	f := &connectFixture{
		clock: newConnectFakeClock(), driver: &fakeLoginDriver{factory: factory},
		accounts: &connectAccountsStub{}, enrollment: &connectEnrollmentStub{},
		locks: usecase.NewAccountLocks(), key: bytes.Repeat([]byte{7}, 32),
	}
	m, err := newConnectManager(context.Background(), f.key, f.accounts, f.enrollment, f.locks, f.driver, f.clock, defaultConnectSettings())
	if err != nil {
		t.Fatal(err)
	}
	f.m = m
	t.Cleanup(m.Close)
	return f
}

func testAccount(id int64) domain.Account {
	return domain.Account{ID: id, CompanyID: 1, Phone: testPhone, Status: domain.StatusConnecting}
}

var testRef = usecase.SyncAccountRef{CompanyID: 1, AccountID: 2}

func (f *connectFixture) start(t *testing.T, mode domain.ConnectMode) domain.ConnectState {
	t.Helper()
	state, err := f.m.Start(t.Context(), testAccount(testRef.AccountID), mode)
	if err != nil {
		t.Fatalf("Start(%s): %v", mode, err)
	}
	return state
}

func (f *connectFixture) waitState(t *testing.T, want domain.ConnectStateName) domain.ConnectState {
	t.Helper()
	var state domain.ConnectState
	eventually(t, "state "+string(want), func() bool {
		state, _ = f.m.Status(testRef.CompanyID, testRef.AccountID)
		return state.State == want
	})
	return state
}

func (f *connectFixture) confirm(t *testing.T, code, password string) (domain.ConnectState, error) {
	t.Helper()
	return f.m.Confirm(t.Context(), testRef.CompanyID, testRef.AccountID, code, password)
}

func expectState(t *testing.T, got domain.ConnectState, err error, want domain.ConnectStateName, code string) {
	t.Helper()
	if err != nil || got.State != want || got.Error != code {
		t.Fatalf("got state %+v, error %v; want %s/%q", got, err, want, code)
	}
}

func (f *connectFixture) expectActivated(t *testing.T) {
	t.Helper()
	calls := f.enrollment.activations()
	if len(calls) != 1 {
		t.Fatalf("ActivateTelegramSession calls = %d, want 1", len(calls))
	}
	call := calls[0]
	if call.userID != testSelfID || call.account.ID != testRef.AccountID || call.account.CompanyID != testRef.CompanyID {
		t.Fatalf("activation for wrong identity: user %d account %+v", call.userID, call.account)
	}
	if call.ciphertext[0] != accountSessionVersion || bytes.Contains(call.ciphertext, testSessionData) {
		t.Fatal("session was not sealed")
	}
	storage, err := NewAccountSessionStorage(&sessionRepositoryStub{value: call.ciphertext}, testRef.CompanyID, testRef.AccountID, f.key)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := storage.LoadSession(t.Context())
	if err != nil || !bytes.Equal(plain, testSessionData) {
		t.Fatalf("sealed session does not decrypt to the login session: %v", err)
	}
	if !f.locks.TryLock(testRef) {
		t.Fatal("account lock was not released after activation")
	}
	f.locks.Unlock(testRef)
}

// --- tests ---

func TestConnectQRActivatesSealedSession(t *testing.T) {
	scanned := make(chan struct{})
	expires := time.Date(2026, 12, 1, 13, 0, 30, 0, time.FixedZone("MSK", 3*3600))
	f := newConnectFixture(t, func() *fakeLoginSession {
		return &fakeLoginSession{qr: func(ctx context.Context, show func(string, time.Time)) error {
			show(testQRURL, expires)
			select {
			case <-scanned:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}
	})
	state := f.start(t, domain.ConnectModeQR)
	if state.State != domain.ConnectStateWaitingQR || state.QRURL != testQRURL || state.ExpiresAt == nil ||
		!state.ExpiresAt.Equal(expires) || state.ExpiresAt.Location() != time.UTC {
		t.Fatalf("first QR state = %+v", state)
	}
	*state.ExpiresAt = time.Time{}
	if current, ok := f.m.Status(1, 2); !ok || current.ExpiresAt == nil || !current.ExpiresAt.Equal(expires) {
		t.Fatalf("returned state aliases internal state: %+v", current)
	}
	if _, err := f.confirm(t, testGoodCode, ""); !errors.Is(err, usecase.ErrConnectNoPendingStep) {
		t.Fatalf("Confirm during waiting_qr: %v", err)
	}
	close(scanned)
	active := f.waitState(t, domain.ConnectStateActive)
	if active.QRURL != "" || active.ExpiresAt != nil || active.Error != "" {
		t.Fatalf("active state leaks fields: %+v", active)
	}
	f.expectActivated(t)
}

func TestConnectQRReissueUpdatesToken(t *testing.T) {
	reissue := make(chan struct{})
	first := time.Date(2026, 12, 1, 10, 0, 30, 0, time.UTC)
	second := first.Add(30 * time.Second)
	f := newConnectFixture(t, func() *fakeLoginSession {
		return &fakeLoginSession{qr: func(ctx context.Context, show func(string, time.Time)) error {
			show(testQRURL, first)
			select {
			case <-reissue:
			case <-ctx.Done():
				return ctx.Err()
			}
			show(testQRURL2, second)
			<-ctx.Done()
			return ctx.Err()
		}}
	})
	if state := f.start(t, domain.ConnectModeQR); state.QRURL != testQRURL || !state.ExpiresAt.Equal(first) {
		t.Fatalf("first token = %+v", state)
	}
	close(reissue)
	eventually(t, "re-issued QR token", func() bool {
		state, _ := f.m.Status(1, 2)
		return state.State == domain.ConnectStateWaitingQR && state.QRURL == testQRURL2 &&
			state.ExpiresAt != nil && state.ExpiresAt.Equal(second)
	})
	if state := f.m.Cancel(1, 2); state.State != domain.ConnectStateCanceled || state.QRURL != "" {
		t.Fatalf("cancel = %+v", state)
	}
}

func TestConnectQRThen2FA(t *testing.T) {
	scanned := make(chan struct{})
	f := newConnectFixture(t, func() *fakeLoginSession {
		return &fakeLoginSession{qr: func(ctx context.Context, show func(string, time.Time)) error {
			show(testQRURL, time.Now())
			<-scanned
			return fmt.Errorf("QR login: %w", errLoginPasswordNeeded)
		}}
	})
	f.start(t, domain.ConnectModeQR)
	close(scanned)
	if state := f.waitState(t, domain.ConnectState2FARequired); state.QRURL != "" || state.ExpiresAt != nil {
		t.Fatalf("2fa state keeps QR fields: %+v", state)
	}
	if _, err := f.confirm(t, testGoodCode, ""); !errors.Is(err, usecase.ErrConnectPasswordRequired) {
		t.Fatalf("missing password: %v", err)
	}
	state, err := f.confirm(t, "", testGoodPass)
	expectState(t, state, err, domain.ConnectStateActive, "")
	f.expectActivated(t)
}

func TestConnectPhoneWithCode(t *testing.T) {
	f := newConnectFixture(t, nil)
	if state := f.start(t, domain.ConnectModePhone); state.State != domain.ConnectStateCodeRequired {
		t.Fatalf("phone start = %+v", state)
	}
	if phones, _, _ := f.driver.session(0).counts(); len(phones) != 1 || phones[0] != testSelfPhone {
		t.Fatalf("code sent to %v, want the account phone digits", phones)
	}
	if _, err := f.confirm(t, "", testGoodPass); !errors.Is(err, usecase.ErrConnectCodeRequired) {
		t.Fatalf("missing code: %v", err)
	}
	state, err := f.confirm(t, testGoodCode, "")
	expectState(t, state, err, domain.ConnectStateActive, "")
	f.expectActivated(t)
}

func phoneWith2FA() *fakeLoginSession {
	return &fakeLoginSession{signIn: func(_ context.Context, _, code, _ string) error {
		if code != testGoodCode {
			return errLoginInvalidCode
		}
		return errLoginPasswordNeeded
	}}
}

func TestConnectPhoneWith2FA(t *testing.T) {
	f := newConnectFixture(t, phoneWith2FA)
	f.start(t, domain.ConnectModePhone)
	state, err := f.confirm(t, testGoodCode, "")
	expectState(t, state, err, domain.ConnectState2FARequired, "")
	if _, err := f.confirm(t, testGoodCode, ""); !errors.Is(err, usecase.ErrConnectPasswordRequired) {
		t.Fatalf("missing password: %v", err)
	}
	state, err = f.confirm(t, "", "wrong")
	if !errors.Is(err, usecase.ErrConnectInvalidPassword) || state.State != domain.ConnectState2FARequired {
		t.Fatalf("wrong password: %+v %v", state, err)
	}
	state, err = f.confirm(t, "", testGoodPass)
	expectState(t, state, err, domain.ConnectStateActive, "")
	f.expectActivated(t)
}

func TestConnectPasswordTogetherWithCode(t *testing.T) {
	t.Run("accepted", func(t *testing.T) {
		f := newConnectFixture(t, phoneWith2FA)
		f.start(t, domain.ConnectModePhone)
		state, err := f.confirm(t, testGoodCode, testGoodPass)
		expectState(t, state, err, domain.ConnectStateActive, "")
		if _, passwords, _ := f.driver.session(0).counts(); passwords != 1 {
			t.Fatalf("password applied %d times", passwords)
		}
		f.expectActivated(t)
	})
	t.Run("wrong password keeps 2fa_required", func(t *testing.T) {
		f := newConnectFixture(t, phoneWith2FA)
		f.start(t, domain.ConnectModePhone)
		state, err := f.confirm(t, testGoodCode, "wrong")
		if !errors.Is(err, usecase.ErrConnectInvalidPassword) || state.State != domain.ConnectState2FARequired {
			t.Fatalf("wrong password with code: %+v %v", state, err)
		}
		state, err = f.confirm(t, "", testGoodPass)
		expectState(t, state, err, domain.ConnectStateActive, "")
	})
	t.Run("no 2FA ignores password", func(t *testing.T) {
		f := newConnectFixture(t, nil)
		f.start(t, domain.ConnectModePhone)
		state, err := f.confirm(t, testGoodCode, testGoodPass)
		expectState(t, state, err, domain.ConnectStateActive, "")
		if _, passwords, _ := f.driver.session(0).counts(); passwords != 0 {
			t.Fatalf("password applied without 2FA")
		}
	})
}

func TestConnectInvalidCodeThenSuccess(t *testing.T) {
	f := newConnectFixture(t, nil)
	f.start(t, domain.ConnectModePhone)
	state, err := f.confirm(t, "00000", "")
	if !errors.Is(err, usecase.ErrConnectInvalidCode) || state.State != domain.ConnectStateCodeRequired {
		t.Fatalf("invalid code: %+v %v", state, err)
	}
	state, err = f.confirm(t, testGoodCode, "")
	expectState(t, state, err, domain.ConnectStateActive, "")
}

func TestConnectFailureLimitEndsAttempt(t *testing.T) {
	f := newConnectFixture(t, phoneWith2FA)
	f.start(t, domain.ConnectModePhone)
	for i := 1; i < connectMaxFailures-1; i++ {
		if _, err := f.confirm(t, "bad", ""); !errors.Is(err, usecase.ErrConnectInvalidCode) {
			t.Fatalf("failure %d: %v", i, err)
		}
	}
	// Code failures and password failures share one counter.
	if state, err := f.confirm(t, testGoodCode, ""); err != nil || state.State != domain.ConnectState2FARequired {
		t.Fatalf("good code: %+v %v", state, err)
	}
	if _, err := f.confirm(t, "", "wrong"); !errors.Is(err, usecase.ErrConnectInvalidPassword) {
		t.Fatalf("failure 4: %v", err)
	}
	state, err := f.confirm(t, "", "wrong")
	expectState(t, state, err, domain.ConnectStateError, domain.ConnectErrorTooManyAttempts)
	if _, err := f.confirm(t, "", testGoodPass); !errors.Is(err, usecase.ErrConnectNoPendingStep) {
		t.Fatalf("Confirm after terminal state: %v", err)
	}
	if len(f.enrollment.activations()) != 0 {
		t.Fatal("ended attempt was activated")
	}
}

func TestConnectPhoneCodeExpired(t *testing.T) {
	f := newConnectFixture(t, func() *fakeLoginSession {
		return &fakeLoginSession{signIn: func(context.Context, string, string, string) error {
			return fmt.Errorf("sign in: %w", errLoginCodeExpired)
		}}
	})
	f.start(t, domain.ConnectModePhone)
	state, err := f.confirm(t, testGoodCode, "")
	expectState(t, state, err, domain.ConnectStateError, domain.ConnectErrorPhoneCodeExpired)
}

func TestConnectFloodWaitReturnsRetryAfter(t *testing.T) {
	f := newConnectFixture(t, func() *fakeLoginSession {
		return &fakeLoginSession{sendCode: func(context.Context, string) (string, error) {
			return "", classifyLoginError(tgerr.New(420, "FLOOD_WAIT_42"))
		}}
	})
	state := f.start(t, domain.ConnectModePhone)
	if state.State != domain.ConnectStateError || state.Error != domain.ConnectErrorFloodWait || state.RetryAfter != 42 {
		t.Fatalf("flood wait state = %+v", state)
	}
}

func TestConnectProfileMismatchLogsOutWithoutSaving(t *testing.T) {
	f := newConnectFixture(t, func() *fakeLoginSession { return &fakeLoginSession{selfPhone: "79990000000"} })
	f.start(t, domain.ConnectModePhone)
	state, err := f.confirm(t, testGoodCode, "")
	expectState(t, state, err, domain.ConnectStateError, domain.ConnectErrorProfileMismatch)
	if _, _, logouts := f.driver.session(0).counts(); logouts != 1 {
		t.Fatalf("foreign profile logouts = %d, want 1", logouts)
	}
	if len(f.enrollment.activations()) != 0 {
		t.Fatal("foreign profile session was saved")
	}
}

func TestConnectAccountChanged(t *testing.T) {
	t.Run("activation conflict", func(t *testing.T) {
		f := newConnectFixture(t, nil)
		f.enrollment.err = fmt.Errorf("%w: account identity changed", domain.ErrConflict)
		f.start(t, domain.ConnectModePhone)
		state, err := f.confirm(t, testGoodCode, "")
		expectState(t, state, err, domain.ConnectStateError, domain.ConnectErrorAccountChanged)
		if !f.locks.TryLock(testRef) {
			t.Fatal("lock not released after a conflict")
		}
	})
	t.Run("lock held until deadline", func(t *testing.T) {
		f := newConnectFixture(t, nil)
		if !f.locks.TryLock(testRef) {
			t.Fatal("lock unexpectedly busy")
		}
		state := f.start(t, domain.ConnectModeQR)
		if state.State != domain.ConnectStateWaitingQR {
			t.Fatalf("start = %+v", state)
		}
		f.clock.waitTimer(t, connectLockPoll)
		f.clock.Advance(connectLockPoll)
		f.clock.waitTimer(t, connectLockPoll)
		f.clock.Advance(connectAttemptTimeout)
		state = f.waitState(t, domain.ConnectStateError)
		if state.Error != domain.ConnectErrorAccountChanged || len(f.enrollment.activations()) != 0 {
			t.Fatalf("busy lock result = %+v, activations %d", state, len(f.enrollment.activations()))
		}
	})
	t.Run("lock released while waiting", func(t *testing.T) {
		f := newConnectFixture(t, nil)
		f.locks.TryLock(testRef)
		f.start(t, domain.ConnectModeQR)
		f.clock.waitTimer(t, connectLockPoll)
		f.locks.Unlock(testRef)
		f.clock.Advance(connectLockPoll)
		f.waitState(t, domain.ConnectStateActive)
		f.expectActivated(t)
	})
	t.Run("activation failure is internal", func(t *testing.T) {
		f := newConnectFixture(t, nil)
		f.enrollment.err = errors.New("database is down")
		f.start(t, domain.ConnectModePhone)
		state, err := f.confirm(t, testGoodCode, "")
		expectState(t, state, err, domain.ConnectStateError, domain.ConnectErrorInternal)
	})
}

func TestConnectAttemptTimeout(t *testing.T) {
	f := newConnectFixture(t, nil)
	f.start(t, domain.ConnectModePhone)
	f.clock.Advance(connectAttemptTimeout - time.Second)
	if state, _ := f.m.Status(1, 2); state.State != domain.ConnectStateCodeRequired {
		t.Fatalf("attempt ended early: %+v", state)
	}
	f.clock.Advance(time.Second)
	state := f.waitState(t, domain.ConnectStateError)
	if state.Error != domain.ConnectErrorTimeout {
		t.Fatalf("timeout state = %+v", state)
	}
}

func TestConnectCancel(t *testing.T) {
	f := newConnectFixture(t, nil)
	if state := f.m.Cancel(1, 2); state.State != domain.ConnectStateIdle {
		t.Fatalf("cancel without attempt = %+v", state)
	}
	if _, ok := f.m.Status(1, 2); ok {
		t.Fatal("cancel without attempt created an entry")
	}
	f.start(t, domain.ConnectModePhone)
	if state := f.m.Cancel(1, 2); state.State != domain.ConnectStateCanceled {
		t.Fatalf("cancel = %+v", state)
	}
	if state, ok := f.m.Status(1, 2); !ok || state.State != domain.ConnectStateCanceled {
		t.Fatalf("status after cancel = %+v %t", state, ok)
	}
	if state := f.m.Cancel(1, 2); state.State != domain.ConnectStateCanceled {
		t.Fatalf("repeated cancel = %+v", state)
	}
	if _, err := f.confirm(t, testGoodCode, ""); !errors.Is(err, usecase.ErrConnectNoPendingStep) {
		t.Fatalf("Confirm after cancel: %v", err)
	}
	// A terminal state other than canceled is kept by Cancel.
	f2 := newConnectFixture(t, nil)
	f2.start(t, domain.ConnectModePhone)
	f2.confirm(t, testGoodCode, "")
	if state := f2.m.Cancel(1, 2); state.State != domain.ConnectStateActive {
		t.Fatalf("cancel of an active attempt = %+v", state)
	}
}

func TestConnectModeSwitchReplacesAttempt(t *testing.T) {
	qrExited := make(chan struct{})
	f := newConnectFixture(t, func() *fakeLoginSession {
		return &fakeLoginSession{qr: func(ctx context.Context, show func(string, time.Time)) error {
			show(testQRURL, time.Now())
			<-ctx.Done()
			close(qrExited)
			return ctx.Err()
		}}
	})
	f.start(t, domain.ConnectModeQR)
	state := f.start(t, domain.ConnectModePhone)
	if state.State != domain.ConnectStateCodeRequired {
		t.Fatalf("switched state = %+v", state)
	}
	select {
	case <-qrExited:
	default:
		t.Fatal("old attempt goroutine still running after switch")
	}
	if f.driver.logins() != 2 {
		t.Fatalf("logins = %d, want 2", f.driver.logins())
	}
}

func TestConnectRepeatedStartIsIdempotent(t *testing.T) {
	f := newConnectFixture(t, nil)
	first := f.start(t, domain.ConnectModePhone)
	second := f.start(t, domain.ConnectModePhone)
	if first.State != domain.ConnectStateCodeRequired || second != first || f.driver.logins() != 1 {
		t.Fatalf("repeat start = %+v / %+v, logins %d", first, second, f.driver.logins())
	}
	// After a terminal state a new attempt starts.
	f.m.Cancel(1, 2)
	if state := f.start(t, domain.ConnectModePhone); state.State != domain.ConnectStateCodeRequired || f.driver.logins() != 2 {
		t.Fatalf("restart = %+v, logins %d", state, f.driver.logins())
	}
}

func TestConnectTerminalStateRetention(t *testing.T) {
	f := newConnectFixture(t, nil)
	f.start(t, domain.ConnectModePhone)
	f.m.Cancel(1, 2)
	f.clock.Advance(connectTerminalRetention - time.Second)
	if state, ok := f.m.Status(1, 2); !ok || state.State != domain.ConnectStateCanceled {
		t.Fatalf("terminal state dropped early: %+v %t", state, ok)
	}
	f.clock.Advance(time.Second)
	if state, ok := f.m.Status(1, 2); ok || state.State != domain.ConnectStateIdle {
		t.Fatalf("terminal state kept after retention: %+v %t", state, ok)
	}
}

func TestConnectAttemptsLimit(t *testing.T) {
	f := newConnectFixture(t, nil)
	for id := int64(1); id <= connectMaxAttempts; id++ {
		if _, err := f.m.Start(t.Context(), testAccount(id), domain.ConnectModePhone); err != nil {
			t.Fatalf("attempt %d: %v", id, err)
		}
	}
	extra := testAccount(connectMaxAttempts + 1)
	if _, err := f.m.Start(t.Context(), extra, domain.ConnectModePhone); !errors.Is(err, usecase.ErrConnectAttemptsLimit) || !errors.Is(err, domain.ErrUnavailable) {
		t.Fatalf("attempt over the limit: %v", err)
	}
	f.m.Cancel(1, 1)
	if _, err := f.m.Start(t.Context(), extra, domain.ConnectModePhone); err != nil {
		t.Fatalf("attempt after a slot was freed: %v", err)
	}
}

func TestConnectStartWaitTimeoutCancelsAttempt(t *testing.T) {
	logs := captureConnectLogs(t)
	exited := make(chan struct{})
	f := newConnectFixture(t, func() *fakeLoginSession {
		return &fakeLoginSession{qr: func(ctx context.Context, _ func(string, time.Time)) error {
			<-ctx.Done()
			close(exited)
			return ctx.Err()
		}}
	})
	result := make(chan error, 1)
	go func() {
		ctx := requestid.WithContext(context.Background(), "start-timeout")
		_, err := f.m.Start(ctx, testAccount(2), domain.ConnectModeQR)
		result <- err
	}()
	f.clock.waitTimer(t, connectStartWait)
	f.clock.Advance(connectStartWait)
	if err := <-result; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Start without first state: %v", err)
	}
	select {
	case <-exited:
	default:
		t.Fatal("attempt was not canceled before Start returned")
	}
	if state, _ := f.m.Status(1, 2); state.State != domain.ConnectStateCanceled {
		t.Fatalf("state after Start timeout = %+v", state)
	}
	assertConnectLog(t, logs.String(), `"request_id":"start-timeout"`, `"phase":"qr_token"`, `"result":"started"`)
	assertConnectLog(t, logs.String(), `"request_id":"start-timeout"`, "telegram connect wait timed out", `"phase":"initial_state"`)
}

func TestConfirmWithoutPendingStep(t *testing.T) {
	f := newConnectFixture(t, nil)
	if _, err := f.confirm(t, testGoodCode, ""); !errors.Is(err, usecase.ErrConnectNoPendingStep) {
		t.Fatalf("no attempt: %v", err)
	}
	f.start(t, domain.ConnectModeQR)
	f.waitState(t, domain.ConnectStateActive)
	if _, err := f.confirm(t, testGoodCode, ""); !errors.Is(err, usecase.ErrConnectNoPendingStep) {
		t.Fatalf("terminal attempt: %v", err)
	}
}

func TestConfirmStepTimeoutAndBusyStep(t *testing.T) {
	release := make(chan struct{})
	f := newConnectFixture(t, func() *fakeLoginSession {
		return &fakeLoginSession{signIn: func(ctx context.Context, _, _, _ string) error {
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}
	})
	f.start(t, domain.ConnectModePhone)
	result := make(chan error, 1)
	go func() {
		_, err := f.m.Confirm(context.Background(), 1, 2, testGoodCode, "")
		result <- err
	}()
	f.clock.waitTimer(t, connectStepWait)
	if _, err := f.confirm(t, testGoodCode, ""); !errors.Is(err, usecase.ErrConnectNoPendingStep) {
		t.Fatalf("concurrent Confirm: %v", err)
	}
	f.clock.Advance(connectStepWait)
	if err := <-result; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("slow step: %v", err)
	}
	if state, _ := f.m.Status(1, 2); state.State != domain.ConnectStateCodeRequired {
		t.Fatalf("attempt did not continue: %+v", state)
	}
	close(release)
	f.waitState(t, domain.ConnectStateActive)
	f.expectActivated(t)
}

func TestConnectLogOut(t *testing.T) {
	f := newConnectFixture(t, nil)
	if err := f.m.LogOut(t.Context(), 1, 2); !errors.Is(err, usecase.ErrTelegramSessionMissing) {
		t.Fatalf("logout without session: %v", err)
	}
	f.accounts.value = []byte{accountSessionVersion, 1, 2, 3}
	if err := f.m.LogOut(t.Context(), 1, 2); !errors.Is(err, usecase.ErrTelegramSessionInvalid) || errors.Is(err, usecase.ErrTelegramSessionMissing) {
		t.Fatalf("logout with unreadable session: %v", err)
	}
	storage, err := NewAccountSessionStorage(f.accounts, 1, 2, f.key)
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.StoreSession(t.Context(), testSessionData); err != nil {
		t.Fatal(err)
	}
	stored := bytes.Clone(f.accounts.value)
	if err := f.m.LogOut(t.Context(), 1, 2); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if len(f.driver.saved) != 1 || !bytes.Equal(f.driver.saved[0], testSessionData) {
		t.Fatal("saved session was not logged out with its plaintext")
	}
	if !bytes.Equal(f.accounts.value, stored) {
		t.Fatal("logout wrote the session back")
	}
	f.driver.logoutErr = errors.New("AUTH_KEY_UNREGISTERED")
	if err := f.m.LogOut(t.Context(), 1, 2); err == nil || errors.Is(err, usecase.ErrTelegramSessionMissing) {
		t.Fatalf("failed logout: %v", err)
	}
	f.accounts.loadErr = domain.ErrNotFound
	if err := f.m.LogOut(t.Context(), 1, 2); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing account: %v", err)
	}
}

func TestConnectCloseStopsAttemptsWithoutLeaks(t *testing.T) {
	baseline := runtime.NumGoroutine()
	release := make(chan struct{})
	defer close(release)
	f := &connectFixture{
		clock: newConnectFakeClock(), accounts: &connectAccountsStub{}, enrollment: &connectEnrollmentStub{},
		locks: usecase.NewAccountLocks(), key: bytes.Repeat([]byte{7}, 32),
	}
	f.driver = &fakeLoginDriver{factory: func() *fakeLoginSession {
		return &fakeLoginSession{
			qr: func(ctx context.Context, show func(string, time.Time)) error {
				show(testQRURL, time.Now())
				<-ctx.Done()
				return ctx.Err()
			},
			signIn: func(ctx context.Context, _, _, _ string) error {
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			},
		}
	}}
	m, err := newConnectManager(context.Background(), f.key, f.accounts, f.enrollment, f.locks, f.driver, f.clock, defaultConnectSettings())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(t.Context(), testAccount(1), domain.ConnectModeQR); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(t.Context(), testAccount(2), domain.ConnectModePhone); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(t.Context(), testAccount(3), domain.ConnectModePhone); err != nil {
		t.Fatal(err)
	}
	confirmed := make(chan domain.ConnectState, 1)
	go func() {
		state, _ := m.Confirm(context.Background(), 1, 3, testGoodCode, "")
		confirmed <- state
	}()
	f.clock.waitTimer(t, connectStepWait)

	m.Close()
	if state := <-confirmed; state.State != domain.ConnectStateCanceled {
		t.Fatalf("in-flight Confirm after Close = %+v", state)
	}
	for id := int64(1); id <= 3; id++ {
		if state, _ := m.Status(1, id); state.State != domain.ConnectStateCanceled {
			t.Fatalf("attempt %d after Close = %+v", id, state)
		}
	}
	if _, err := m.Start(t.Context(), testAccount(4), domain.ConnectModeQR); !errors.Is(err, usecase.ErrTelegramUnavailable) {
		t.Fatalf("Start after Close: %v", err)
	}
	m.Close()
	eventually(t, "goroutines back to baseline", func() bool { return runtime.NumGoroutine() <= baseline })
}

func TestConnectRootContextCancelStopsAttempts(t *testing.T) {
	root, cancel := context.WithCancel(context.Background())
	f := &connectFixture{clock: newConnectFakeClock(), driver: &fakeLoginDriver{}, key: bytes.Repeat([]byte{7}, 32)}
	m, err := newConnectManager(root, f.key, &connectAccountsStub{}, &connectEnrollmentStub{}, usecase.NewAccountLocks(), f.driver, f.clock, defaultConnectSettings())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if _, err := m.Start(t.Context(), testAccount(2), domain.ConnectModePhone); err != nil {
		t.Fatal(err)
	}
	cancel()
	eventually(t, "canceled attempt", func() bool {
		state, _ := m.Status(1, 2)
		return state.State == domain.ConnectStateCanceled
	})
}

func TestNewConnectManagerValidation(t *testing.T) {
	ctx := t.Context()
	accounts, enrollment, locks := &connectAccountsStub{}, &connectEnrollmentStub{}, usecase.NewAccountLocks()
	configured := config.TelegramConfig{APIID: 1, APIHash: "hash", SessionKey: make([]byte, 32)}
	if _, err := NewConnectManager(ctx, config.TelegramConfig{}, accounts, enrollment, locks); !errors.Is(err, usecase.ErrTelegramUnavailable) {
		t.Fatalf("unconfigured: %v", err)
	}
	var nilEnrollment *connectEnrollmentStub
	for name, build := range map[string]func() (*ConnectManager, error){
		"nil locks":    func() (*ConnectManager, error) { return NewConnectManager(ctx, configured, accounts, enrollment, nil) },
		"nil accounts": func() (*ConnectManager, error) { return NewConnectManager(ctx, configured, nil, enrollment, locks) },
		"typed nil repo": func() (*ConnectManager, error) {
			return NewConnectManager(ctx, configured, accounts, nilEnrollment, locks)
		},
		"nil enrollment": func() (*ConnectManager, error) { return NewConnectManager(ctx, configured, accounts, nil, locks) },
		"nil root context": func() (*ConnectManager, error) {
			return NewConnectManager(nil, configured, accounts, enrollment, locks)
		},
		"malformed proxy": func() (*ConnectManager, error) {
			c := configured
			c.Proxy = "ftp://proxy"
			return NewConnectManager(ctx, c, accounts, enrollment, locks)
		},
	} {
		if _, err := build(); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: %v", name, err)
		}
	}
	m, err := NewConnectManager(ctx, configured, accounts, enrollment, locks)
	if err != nil {
		t.Fatal(err)
	}
	m.Close()
}

func TestConnectStartValidatesInput(t *testing.T) {
	f := newConnectFixture(t, nil)
	noPhone := testAccount(2)
	noPhone.Phone = ""
	for name, tc := range map[string]struct {
		account domain.Account
		mode    domain.ConnectMode
	}{
		"bad mode":  {testAccount(2), "sms"},
		"no phone":  {noPhone, domain.ConnectModeQR},
		"bad scope": {domain.Account{ID: 2, Phone: testPhone}, domain.ConnectModeQR},
	} {
		if _, err := f.m.Start(t.Context(), tc.account, tc.mode); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if f.driver.logins() != 0 {
		t.Fatal("invalid input started a login")
	}
}

func TestClassifyLoginError(t *testing.T) {
	var flood *loginFloodWaitError
	if err := classifyLoginError(fmt.Errorf("send code: %w", tgerr.New(420, "FLOOD_WAIT_42"))); !errors.As(err, &flood) || flood.wait != 42*time.Second {
		t.Fatalf("flood wait: %v", err)
	}
	for _, tc := range []struct {
		err  error
		want error
	}{
		{tgerr.New(400, "PHONE_CODE_INVALID"), errLoginInvalidCode},
		{tgerr.New(400, "PHONE_CODE_EXPIRED"), errLoginCodeExpired},
		{auth.ErrPasswordAuthNeeded, errLoginPasswordNeeded},
		{fmt.Errorf("import: %w", tgerr.New(401, "SESSION_PASSWORD_NEEDED")), errLoginPasswordNeeded},
		{auth.ErrPasswordInvalid, errLoginInvalidPassword},
		{&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}, errLoginUnavailable},
	} {
		if got := classifyLoginError(tc.err); !errors.Is(got, tc.want) || !errors.Is(got, tc.err) {
			t.Errorf("%v classified as %v", tc.err, got)
		}
	}
	other := tgerr.New(400, "PHONE_NUMBER_INVALID")
	if got := classifyLoginError(other); got != other {
		t.Errorf("unknown error changed: %v", got)
	}
	if got := retryAfterSeconds(1500 * time.Millisecond); got != 2 {
		t.Errorf("retry_after rounds up: %d", got)
	}
	if got := retryAfterSeconds(0); got != 1 {
		t.Errorf("retry_after minimum: %d", got)
	}
}

func TestConnectStateFieldsMatchState(t *testing.T) {
	expires := time.Now()
	full := domain.ConnectState{QRURL: "url", ExpiresAt: &expires, Error: domain.ConnectErrorFloodWait, RetryAfter: 5}
	for _, tc := range []struct {
		state      domain.ConnectStateName
		error      string
		qr, retry  bool
		keepsError bool
	}{
		{state: domain.ConnectStateWaitingQR, qr: true},
		{state: domain.ConnectStateCodeRequired},
		{state: domain.ConnectStateActive},
		{state: domain.ConnectStateError, error: domain.ConnectErrorFloodWait, retry: true, keepsError: true},
		{state: domain.ConnectStateError, error: domain.ConnectErrorInternal, keepsError: true},
	} {
		in := full
		in.State, in.Error = tc.state, tc.error
		if tc.error == "" {
			in.Error = "leak"
		}
		got := cloneConnectState(in)
		if (got.QRURL != "") != tc.qr || (got.ExpiresAt != nil) != tc.qr || (got.RetryAfter != 0) != tc.retry || (got.Error != "") != tc.keepsError {
			t.Errorf("%s/%s: %+v", tc.state, tc.error, got)
		}
		if got.ExpiresAt != nil && got.ExpiresAt == in.ExpiresAt {
			t.Error("ExpiresAt aliases the source")
		}
	}
}

func TestConnectLogsHideSecrets(t *testing.T) {
	logs := captureConnectLogs(t)
	f := newConnectFixture(t, func() *fakeLoginSession {
		return &fakeLoginSession{
			password: func(_ context.Context, password string) error {
				return fmt.Errorf("provider echoed %s", password)
			},
			signIn: func(context.Context, string, string, string) error {
				return errLoginPasswordNeeded
			},
		}
	})
	startCtx := requestid.WithContext(t.Context(), "phone-start")
	state, err := f.m.Start(startCtx, testAccount(testRef.AccountID), domain.ConnectModePhone)
	expectState(t, state, err, domain.ConnectStateCodeRequired, "")
	confirmCtx := requestid.WithContext(t.Context(), "phone-confirm")
	state, err = f.m.Confirm(confirmCtx, testRef.CompanyID, testRef.AccountID, testGoodCode, testGoodPass)
	expectState(t, state, err, domain.ConnectStateError, domain.ConnectErrorInternal)
	f2 := newConnectFixture(t, nil)
	f2.start(t, domain.ConnectModeQR)
	f2.waitState(t, domain.ConnectStateActive)

	f.m.Close()
	f2.m.Close()
	out := logs.String()
	assertConnectLog(t, out, `"request_id":"phone-start"`, `"phase":"send_code"`, `"result":"ready"`)
	assertConnectLog(t, out, `"request_id":"phone-confirm"`, `"connect_request_id":"phone-start"`, `"phase":"sign_in"`, `"result":"2fa_required"`)
	assertConnectLog(t, out, `"request_id":"phone-confirm"`, `"phase":"verify_2fa"`, `"result":"failed"`)
	assertConnectLog(t, out, `"request_id":"phone-start"`, `"error_code":"`+domain.ConnectErrorInternal+`"`)
	assertConnectLog(t, out, `"phase":"qr_token"`, `"result":"ready"`)
	for _, secret := range []string{testGoodCode, testGoodPass, testQRURL, testSelfPhone, "***1234", "code-hash", string(testSessionData)} {
		if strings.Contains(out, secret) {
			t.Fatalf("logs contain a secret %q: %s", secret, out)
		}
	}
}

type lockedWriter struct {
	mu sync.Mutex
	w  *bytes.Buffer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func captureConnectLogs(t *testing.T) *lockedWriter {
	t.Helper()
	logs := &lockedWriter{w: &bytes.Buffer{}}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return logs
}

func (l *lockedWriter) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.String()
}

func assertConnectLog(t *testing.T, logs string, fields ...string) {
	t.Helper()
	for _, line := range strings.Split(logs, "\n") {
		found := true
		for _, field := range fields {
			found = found && strings.Contains(line, field)
		}
		if found {
			return
		}
	}
	t.Errorf("no log line contains %q in %s", fields, logs)
}

func TestConnectManagerLogOutClearsTerminalActiveStatusImmediately(t *testing.T) {
	f := newConnectFixture(t, nil)
	f.start(t, domain.ConnectModeQR)
	f.waitState(t, domain.ConnectStateActive)

	if state, ok := f.m.Status(testRef.CompanyID, testRef.AccountID); !ok || state.State != domain.ConnectStateActive {
		t.Fatalf("expected cached active status before disconnect, got ok=%v state=%+v", ok, state)
	}
	if err := f.m.LogOut(t.Context(), testRef.CompanyID, testRef.AccountID); err != nil && !errors.Is(err, usecase.ErrTelegramSessionMissing) {
		t.Fatalf("LogOut failed unexpectedly: %v", err)
	}
	if state, ok := f.m.Status(testRef.CompanyID, testRef.AccountID); ok || state.State != domain.ConnectStateIdle {
		t.Fatalf("expected idle status immediately after LogOut, got ok=%v state=%+v", ok, state)
	}
}
