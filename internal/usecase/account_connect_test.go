package usecase_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

const connectCompanyID, connectAccountID = 7, 11

type enrollmentRepoStub struct {
	account         domain.Account
	loadCalls       int
	disconnectCalls int
	disconnectErr   error
	events          *[]string
}

func (r *enrollmentRepoStub) LoadTelegramEnrollment(_ context.Context, companyID, accountID int64) (domain.Account, error) {
	r.loadCalls++
	if companyID != r.account.CompanyID || accountID != r.account.ID {
		return domain.Account{}, fmt.Errorf("%w: account not found", domain.ErrNotFound)
	}
	return r.account, nil
}

func (r *enrollmentRepoStub) ActivateTelegramSession(context.Context, domain.Account, int64, []byte) error {
	return errors.New("not used by AccountConnectUsecase")
}

func (r *enrollmentRepoStub) Disconnect(_ context.Context, companyID, accountID int64) error {
	r.disconnectCalls++
	if r.events != nil {
		*r.events = append(*r.events, "disconnect")
	}
	if companyID != r.account.CompanyID || accountID != r.account.ID {
		return domain.ErrNotFound
	}
	if r.disconnectErr != nil {
		return r.disconnectErr
	}
	r.account.Status = domain.StatusDisconnected
	return nil
}

type connectorStub struct {
	startCalls   int
	startAccount domain.Account
	startMode    domain.ConnectMode
	state        domain.ConnectState
	hasAttempt   bool
	confirmCalls int
	code         string
	password     string
	cancelCalls  int
	logoutCalls  int
	logoutErr    error
	logoutCtx    func(context.Context)
	events       *[]string
}

func (c *connectorStub) Start(_ context.Context, account domain.Account, mode domain.ConnectMode) (domain.ConnectState, error) {
	c.startCalls++
	c.startAccount, c.startMode = account, mode
	return c.state, nil
}

func (c *connectorStub) Status(companyID, accountID int64) (domain.ConnectState, bool) {
	if companyID != connectCompanyID || accountID != connectAccountID {
		panic("status requested for another account")
	}
	return c.state, c.hasAttempt
}

func (c *connectorStub) Confirm(_ context.Context, _, _ int64, code, password string) (domain.ConnectState, error) {
	c.confirmCalls++
	c.code, c.password = code, password
	return c.state, nil
}

func (c *connectorStub) Cancel(int64, int64) domain.ConnectState {
	c.cancelCalls++
	if c.events != nil {
		*c.events = append(*c.events, "cancel")
	}
	return domain.ConnectState{State: domain.ConnectStateCanceled}
}

func (c *connectorStub) LogOut(ctx context.Context, _, _ int64) error {
	c.logoutCalls++
	if c.events != nil {
		*c.events = append(*c.events, "logout")
	}
	if c.logoutCtx != nil {
		c.logoutCtx(ctx)
	}
	return c.logoutErr
}

func (c *connectorStub) touched() bool {
	return c.startCalls+c.confirmCalls+c.cancelCalls+c.logoutCalls > 0
}

func connectOwnerCtx() context.Context {
	return domain.WithAuthClaims(context.Background(), domain.AuthClaims{
		CompanyID: connectCompanyID, UserID: 3, Role: domain.RoleOwner,
	})
}

func connectManagerCtx() context.Context {
	employeeID := int64(30)
	return domain.WithAuthClaims(context.Background(), domain.AuthClaims{
		CompanyID: connectCompanyID, UserID: 4, Role: domain.RoleManager, EmployeeID: &employeeID,
	})
}

func newEnrollment(status domain.AccountStatus) *enrollmentRepoStub {
	return &enrollmentRepoStub{account: domain.Account{
		ID: connectAccountID, CompanyID: connectCompanyID, Phone: "+10000000011", TelegramUserID: 77, Status: status,
	}}
}

func TestAccountConnectStartAllowedStatusesUseStoredAccount(t *testing.T) {
	for _, status := range []domain.AccountStatus{domain.StatusConnecting, domain.StatusDisconnected, domain.StatusBanned} {
		for _, tc := range []struct{ in, want domain.ConnectMode }{
			{"", domain.ConnectModeQR}, {domain.ConnectModeQR, domain.ConnectModeQR}, {domain.ConnectModePhone, domain.ConnectModePhone},
		} {
			repo := newEnrollment(status)
			connector := &connectorStub{state: domain.ConnectState{State: domain.ConnectStateWaitingQR, QRURL: "tg://login?token=x"}}
			u := usecase.NewAccountConnectUsecase(repo, connector, nil)
			got, err := u.Start(connectOwnerCtx(), connectCompanyID, connectAccountID, tc.in)
			if err != nil || got != connector.state {
				t.Fatalf("status %s mode %q: got %+v, %v", status, tc.in, got, err)
			}
			if connector.startCalls != 1 || connector.startMode != tc.want || !reflect.DeepEqual(connector.startAccount, repo.account) {
				t.Fatalf("status %s mode %q: connector got calls=%d mode=%q account=%+v",
					status, tc.in, connector.startCalls, connector.startMode, connector.startAccount)
			}
		}
	}
}

func TestAccountConnectStartRejectsActiveUnknownStatusAndInvalidMode(t *testing.T) {
	for _, tc := range []struct {
		status domain.AccountStatus
		want   error
	}{{domain.StatusActive, usecase.ErrAccountAlreadyConnected}, {"unknown", domain.ErrConflict}} {
		connector := &connectorStub{}
		u := usecase.NewAccountConnectUsecase(newEnrollment(tc.status), connector, nil)
		_, err := u.Start(connectOwnerCtx(), connectCompanyID, connectAccountID, domain.ConnectModeQR)
		if !errors.Is(err, tc.want) || !errors.Is(err, domain.ErrConflict) || connector.touched() {
			t.Fatalf("status %q: err=%v connector touched=%v", tc.status, err, connector.touched())
		}
	}

	repo := newEnrollment(domain.StatusConnecting)
	connector := &connectorStub{}
	u := usecase.NewAccountConnectUsecase(repo, connector, nil)
	if _, err := u.Start(connectOwnerCtx(), connectCompanyID, connectAccountID, "sms"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("invalid mode: got %v", err)
	}
	if repo.loadCalls != 0 || connector.touched() {
		t.Fatal("invalid mode reached repository or connector")
	}
}

func TestAccountConnectEnforcesIDsOwnerAndCompanyScope(t *testing.T) {
	ops := map[string]func(*usecase.AccountConnectUsecase, context.Context, int64, int64) error{
		"start": func(u *usecase.AccountConnectUsecase, ctx context.Context, company, account int64) error {
			_, err := u.Start(ctx, company, account, domain.ConnectModeQR)
			return err
		},
		"status": func(u *usecase.AccountConnectUsecase, ctx context.Context, company, account int64) error {
			_, err := u.Status(ctx, company, account)
			return err
		},
		"confirm": func(u *usecase.AccountConnectUsecase, ctx context.Context, company, account int64) error {
			_, err := u.Confirm(ctx, company, account, "12345", "")
			return err
		},
		"cancel": func(u *usecase.AccountConnectUsecase, ctx context.Context, company, account int64) error {
			return u.Cancel(ctx, company, account)
		},
		"disconnect": func(u *usecase.AccountConnectUsecase, ctx context.Context, company, account int64) error {
			_, err := u.Disconnect(ctx, company, account)
			return err
		},
	}
	foreignOwner := domain.WithAuthClaims(context.Background(), domain.AuthClaims{
		CompanyID: connectCompanyID + 1, UserID: 9, Role: domain.RoleOwner,
	})
	for name, op := range ops {
		for _, tc := range []struct {
			label            string
			ctx              context.Context
			company, account int64
			want             error
			wantLoad         bool
		}{
			{"zero company", connectOwnerCtx(), 0, connectAccountID, domain.ErrValidation, false},
			{"zero account", connectOwnerCtx(), connectCompanyID, 0, domain.ErrValidation, false},
			{"manager", connectManagerCtx(), connectCompanyID, connectAccountID, domain.ErrForbidden, false},
			{"foreign account", foreignOwner, connectCompanyID + 1, connectAccountID, domain.ErrNotFound, true},
			{"missing account", connectOwnerCtx(), connectCompanyID, connectAccountID + 1, domain.ErrNotFound, true},
		} {
			repo := newEnrollment(domain.StatusConnecting)
			connector := &connectorStub{}
			u := usecase.NewAccountConnectUsecase(repo, connector, nil)
			err := op(u, tc.ctx, tc.company, tc.account)
			if !errors.Is(err, tc.want) {
				t.Fatalf("%s/%s: got %v, want %v", name, tc.label, err, tc.want)
			}
			if (repo.loadCalls > 0) != tc.wantLoad || connector.touched() || repo.disconnectCalls != 0 {
				t.Fatalf("%s/%s: load=%d disconnect=%d connector touched=%v",
					name, tc.label, repo.loadCalls, repo.disconnectCalls, connector.touched())
			}
		}
	}
}

func TestAccountConnectWithoutConnector(t *testing.T) {
	var typedNil *connectorStub
	for _, connector := range []usecase.TelegramConnector{nil, typedNil} {
		repo := newEnrollment(domain.StatusActive)
		u := usecase.NewAccountConnectUsecase(repo, connector, nil)
		ctx := connectOwnerCtx()
		if _, err := u.Start(ctx, connectCompanyID, connectAccountID, ""); !errors.Is(err, usecase.ErrTelegramUnavailable) {
			t.Fatalf("start: %v", err)
		}
		if _, err := u.Status(ctx, connectCompanyID, connectAccountID); !errors.Is(err, usecase.ErrTelegramUnavailable) {
			t.Fatalf("status: %v", err)
		}
		if _, err := u.Confirm(ctx, connectCompanyID, connectAccountID, "1", ""); !errors.Is(err, usecase.ErrTelegramUnavailable) {
			t.Fatalf("confirm: %v", err)
		}
		if err := u.Cancel(ctx, connectCompanyID, connectAccountID); !errors.Is(err, usecase.ErrTelegramUnavailable) {
			t.Fatalf("cancel: %v", err)
		}
		got, err := u.Disconnect(ctx, connectCompanyID, connectAccountID)
		want := usecase.DisconnectResult{Status: "disconnected", TelegramLogout: usecase.TelegramLogoutSkipped}
		if err != nil || got != want || repo.disconnectCalls != 1 || repo.account.Status != domain.StatusDisconnected {
			t.Fatalf("disconnect without connector: %+v, %v, calls=%d", got, err, repo.disconnectCalls)
		}
	}
}

func TestAccountConnectStatusReportsIdleWithoutAttempt(t *testing.T) {
	connector := &connectorStub{}
	u := usecase.NewAccountConnectUsecase(newEnrollment(domain.StatusConnecting), connector, nil)
	got, err := u.Status(connectOwnerCtx(), connectCompanyID, connectAccountID)
	if err != nil || got != (domain.ConnectState{State: domain.ConnectStateIdle}) {
		t.Fatalf("no attempt: %+v, %v", got, err)
	}
	connector.state, connector.hasAttempt = domain.ConnectState{State: domain.ConnectStateCodeRequired}, true
	got, err = u.Status(connectOwnerCtx(), connectCompanyID, connectAccountID)
	if err != nil || got != connector.state {
		t.Fatalf("pending attempt: %+v, %v", got, err)
	}
	connector.state = domain.ConnectState{State: domain.ConnectStateActive}
	u = usecase.NewAccountConnectUsecase(newEnrollment(domain.StatusDisconnected), connector, nil)
	got, err = u.Status(connectOwnerCtx(), connectCompanyID, connectAccountID)
	if err != nil || got.State != domain.ConnectStateIdle {
		t.Fatalf("stale success after disconnection: %+v, %v", got, err)
	}
}

func TestAccountConnectConfirmTrimsInputs(t *testing.T) {
	connector := &connectorStub{state: domain.ConnectState{State: domain.ConnectState2FARequired}}
	u := usecase.NewAccountConnectUsecase(newEnrollment(domain.StatusConnecting), connector, nil)
	got, err := u.Confirm(connectOwnerCtx(), connectCompanyID, connectAccountID, " 12345\n", "\t secret ")
	if err != nil || got != connector.state || connector.code != "12345" || connector.password != "secret" {
		t.Fatalf("confirm: %+v, %v, code=%q password=%q", got, err, connector.code, connector.password)
	}
}

func TestAccountConnectCancelIsIdempotent(t *testing.T) {
	connector := &connectorStub{}
	u := usecase.NewAccountConnectUsecase(newEnrollment(domain.StatusConnecting), connector, nil)
	for range 2 {
		if err := u.Cancel(connectOwnerCtx(), connectCompanyID, connectAccountID); err != nil {
			t.Fatal(err)
		}
	}
	if connector.cancelCalls != 2 {
		t.Fatalf("cancel calls = %d", connector.cancelCalls)
	}
}

func TestAccountConnectDisconnectLogoutOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		logoutErr error
		want      usecase.TelegramLogoutResult
	}{
		{"done", nil, usecase.TelegramLogoutDone},
		{"no session", fmt.Errorf("load session: %w", usecase.ErrTelegramSessionMissing), usecase.TelegramLogoutSkipped},
		{"invalid session", usecase.ErrTelegramSessionInvalid, usecase.TelegramLogoutFailed},
		{"timeout", context.DeadlineExceeded, usecase.TelegramLogoutFailed},
		{"network", errors.New("dial failed"), usecase.TelegramLogoutFailed},
	} {
		var events []string
		repo := newEnrollment(domain.StatusActive)
		repo.events = &events
		locks := usecase.NewAccountLocks()
		ref := usecase.SyncAccountRef{CompanyID: connectCompanyID, AccountID: connectAccountID}
		connector := &connectorStub{logoutErr: tc.logoutErr, events: &events}
		connector.logoutCtx = func(ctx context.Context) {
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) > usecase.DisconnectLogoutTimeout || usecase.DisconnectLogoutTimeout != 15*time.Second {
				t.Errorf("%s: logout deadline %v (set=%v)", tc.name, time.Until(deadline), ok)
			}
			if locks.TryLock(ref) {
				t.Errorf("%s: logout ran without the account lock", tc.name)
			}
		}
		u := usecase.NewAccountConnectUsecase(repo, connector, locks)
		got, err := u.Disconnect(connectOwnerCtx(), connectCompanyID, connectAccountID)
		if err != nil || got.Status != "disconnected" || got.TelegramLogout != tc.want {
			t.Fatalf("%s: got %+v, %v", tc.name, got, err)
		}
		if (tc.want == usecase.TelegramLogoutFailed) != (got.LogoutError != nil) {
			t.Fatalf("%s: logout error %v for result %s", tc.name, got.LogoutError, got.TelegramLogout)
		}
		if fmt.Sprint(events) != "[cancel logout disconnect]" || repo.account.Status != domain.StatusDisconnected {
			t.Fatalf("%s: events %v status %s", tc.name, events, repo.account.Status)
		}
		if !locks.TryLock(ref) {
			t.Fatalf("%s: disconnect did not release the account lock", tc.name)
		}
	}
}

func TestAccountConnectDisconnectWhileSyncRunning(t *testing.T) {
	repo := newEnrollment(domain.StatusActive)
	connector := &connectorStub{}
	locks := usecase.NewAccountLocks()
	ref := usecase.SyncAccountRef{CompanyID: connectCompanyID, AccountID: connectAccountID}
	if !locks.TryLock(ref) {
		t.Fatal("fresh lock is busy")
	}
	u := usecase.NewAccountConnectUsecase(repo, connector, locks)
	got, err := u.Disconnect(connectOwnerCtx(), connectCompanyID, connectAccountID)
	if !errors.Is(err, usecase.ErrAccountSyncRunning) || !errors.Is(err, domain.ErrConflict) || got != (usecase.DisconnectResult{}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if connector.cancelCalls != 1 || connector.logoutCalls != 0 || repo.disconnectCalls != 0 || repo.account.Status != domain.StatusActive {
		t.Fatalf("cancel=%d logout=%d disconnect=%d status=%s",
			connector.cancelCalls, connector.logoutCalls, repo.disconnectCalls, repo.account.Status)
	}
	if locks.TryLock(ref) {
		t.Fatal("disconnect released a lock it did not own")
	}
}

func TestAccountConnectDisconnectIsIdempotent(t *testing.T) {
	repo := newEnrollment(domain.StatusActive)
	connector := &connectorStub{}
	u := usecase.NewAccountConnectUsecase(repo, connector, nil)
	for i, want := range []usecase.TelegramLogoutResult{usecase.TelegramLogoutDone, usecase.TelegramLogoutSkipped} {
		got, err := u.Disconnect(connectOwnerCtx(), connectCompanyID, connectAccountID)
		if err != nil || got.TelegramLogout != want {
			t.Fatalf("disconnect %d: %+v, %v", i, got, err)
		}
		connector.logoutErr = usecase.ErrTelegramSessionMissing
	}
	if repo.disconnectCalls != 2 || repo.account.Status != domain.StatusDisconnected {
		t.Fatalf("disconnect calls=%d status=%s", repo.disconnectCalls, repo.account.Status)
	}
}

func TestAccountConnectDisconnectReturnsStorageError(t *testing.T) {
	repo := newEnrollment(domain.StatusActive)
	repo.disconnectErr = errors.New("db down")
	u := usecase.NewAccountConnectUsecase(repo, &connectorStub{}, nil)
	got, err := u.Disconnect(connectOwnerCtx(), connectCompanyID, connectAccountID)
	if !errors.Is(err, repo.disconnectErr) || got != (usecase.DisconnectResult{}) {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestDisconnectResultJSON(t *testing.T) {
	body, err := json.Marshal(usecase.DisconnectResult{
		Status: "disconnected", TelegramLogout: usecase.TelegramLogoutFailed, LogoutError: errors.New("secret detail"),
	})
	if err != nil || string(body) != `{"status":"disconnected","telegram_logout":"failed"}` {
		t.Fatalf("json %s, %v", body, err)
	}
}

func TestAccountConnectErrorTexts(t *testing.T) {
	for err, want := range map[error]struct {
		kind error
		text string
	}{
		usecase.ErrAccountAlreadyConnected: {domain.ErrConflict, "account already connected; disconnect first"},
		usecase.ErrAccountSyncRunning:      {domain.ErrConflict, "account sync is running"},
		usecase.ErrConnectNoPendingStep:    {domain.ErrConflict, "no connect step awaits input"},
		usecase.ErrConnectCodeRequired:     {domain.ErrValidation, "code is required"},
		usecase.ErrConnectPasswordRequired: {domain.ErrValidation, "password is required"},
		usecase.ErrConnectInvalidCode:      {domain.ErrValidation, "invalid code"},
		usecase.ErrConnectInvalidPassword:  {domain.ErrValidation, "invalid password"},
		usecase.ErrConnectAttemptsLimit:    {domain.ErrUnavailable, "too many connect attempts in progress"},
	} {
		if !errors.Is(err, want.kind) || err.Error() != want.kind.Error()+": "+want.text {
			t.Fatalf("%v: want %v with text %q", err, want.kind, want.text)
		}
	}
	if errors.Is(usecase.ErrTelegramSessionMissing, usecase.ErrTelegramSessionInvalid) {
		t.Fatal("missing session must be distinguishable from invalid session")
	}
}
