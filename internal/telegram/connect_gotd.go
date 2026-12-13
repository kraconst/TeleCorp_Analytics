package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/session"
	gotd "github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/telegram/dcs"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/gotd/td/transport"
	"github.com/kraconst/GO_server/internal/config"
	"github.com/kraconst/GO_server/internal/domain"
)

// gotdLoginDriver implements loginDriver with gotd/td.
type gotdLoginDriver struct {
	apiID     int
	apiHash   string
	dial      dcs.DialFunc
	transport string
}

func newGotdLoginDriver(cfg config.TelegramConfig) (*gotdLoginDriver, error) {
	driver := &gotdLoginDriver{
		apiID: cfg.APIID, apiHash: strings.TrimSpace(cfg.APIHash),
		dial: (&net.Dialer{}).DialContext, transport: "tcp",
	}
	if address := strings.TrimSpace(cfg.Proxy); address != "" {
		dialer, err := createProxyDialer(address)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid Telegram proxy configuration", domain.ErrValidation)
		}
		driver.dial = dialer
		driver.transport = "proxy"
	}
	return driver, nil
}

// Login runs fn on a fresh in-memory session with an update dispatcher, which
// QR login needs to observe updateLoginToken.
func (d *gotdLoginDriver) Login(ctx context.Context, logger *slog.Logger, fn func(context.Context, loginSession) error) error {
	storage := &session.StorageMemory{}
	dispatcher := tg.NewUpdateDispatcher()
	loggedIn := qrlogin.OnLoginToken(dispatcher)
	client := gotd.NewClient(d.apiID, d.apiHash, gotd.Options{
		SessionStorage: storage,
		UpdateHandler:  dispatcher,
		Resolver: &loginResolver{
			Resolver: dcs.Plain(dcs.PlainOptions{Dial: d.logDial(logger)}),
			logger:   logger,
		},
		DialTimeout: syncRPCTimeout,
	})
	var completed bool
	err := runClient(ctx, client, func(ctx context.Context) error {
		logConnectPhase(ctx, logger, "mtproto_start", "ready")
		err := fn(ctx, &gotdLoginSession{client: client, storage: storage, loggedIn: loggedIn})
		completed = err == nil
		return err
	})
	if err != nil {
		return err
	}
	if !completed {
		return errors.New("Telegram connection closed before login completed")
	}
	return nil
}

func (d *gotdLoginDriver) logDial(logger *slog.Logger) dcs.DialFunc {
	logger = logger.With("transport", d.transport)
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		logConnectPhase(ctx, logger, "dial", "started")
		start := time.Now()
		conn, err := d.dial(ctx, network, addr)
		logger.InfoContext(ctx, "telegram connect phase",
			"phase", "dial", "result", connectPhaseResult(err), "duration_ms", time.Since(start).Milliseconds())
		return conn, err
	}
}

// loginResolver marks initial MTProto startup once gotd has selected a
// transport connection. Individual candidate dials can run concurrently.
type loginResolver struct {
	dcs.Resolver
	logger  *slog.Logger
	started sync.Once
}

func (r *loginResolver) Primary(ctx context.Context, dc int, list dcs.List) (transport.Conn, error) {
	conn, err := r.Resolver.Primary(ctx, dc, list)
	if err == nil {
		r.started.Do(func() { logConnectPhase(ctx, r.logger, "mtproto_start", "started") })
	}
	return conn, err
}

// LogOutSaved restores the decrypted session in a memory buffer and calls
// auth.logOut. The buffer is discarded, so nothing is written back.
func (d *gotdLoginDriver) LogOutSaved(ctx context.Context, raw []byte) error {
	buffer := &session.StorageMemory{}
	if err := buffer.StoreSession(ctx, raw); err != nil {
		return fmt.Errorf("buffer Telegram session: %w", err)
	}
	if _, err := loadSavedAuthKey(ctx, &session.Loader{Storage: buffer}); err != nil {
		return err
	}
	client := gotd.NewClient(d.apiID, d.apiHash, gotd.Options{
		SessionStorage: buffer,
		Resolver:       dcs.Plain(dcs.PlainOptions{Dial: d.dial}),
		NoUpdates:      true,
		DialTimeout:    syncRPCTimeout,
	})
	var completed bool
	err := runClient(ctx, client, func(ctx context.Context) error {
		if _, err := client.API().AuthLogOut(ctx); err != nil {
			return classifyLoginError(err)
		}
		completed = true
		return nil
	})
	if err != nil {
		return err
	}
	if !completed {
		return errors.New("Telegram connection closed before logout completed")
	}
	return nil
}

// runClient runs client.Run bounded only by ctx. gotd's Run returns nil when
// its context is canceled, so callers track completion themselves.
func runClient(ctx context.Context, client *gotd.Client, fn func(context.Context) error) error {
	err := client.Run(ctx, fn)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return classifyLoginError(err)
	}
	return nil
}

// gotdLoginSession implements loginSession on an initialized gotd client.
type gotdLoginSession struct {
	client   *gotd.Client
	storage  *session.StorageMemory
	loggedIn qrlogin.LoggedIn
}

func (s *gotdLoginSession) QR(ctx context.Context, show func(string, time.Time)) error {
	_, err := s.client.QR().Auth(ctx, s.loggedIn, func(_ context.Context, token qrlogin.Token) error {
		show(token.URL(), token.Expires().UTC())
		return nil
	})
	if err != nil {
		return classifyLoginError(fmt.Errorf("QR login: %w", err))
	}
	return nil
}

func (s *gotdLoginSession) SendCode(ctx context.Context, phone string) (string, error) {
	sent, err := s.client.Auth().SendCode(ctx, phone, auth.SendCodeOptions{})
	if err != nil {
		return "", classifyLoginError(err)
	}
	code, ok := sent.(*tg.AuthSentCode)
	if !ok || code.PhoneCodeHash == "" {
		return "", fmt.Errorf("unexpected Telegram send code response %T", sent)
	}
	return code.PhoneCodeHash, nil
}

func (s *gotdLoginSession) SignIn(ctx context.Context, phone, code, hash string) error {
	if _, err := s.client.Auth().SignIn(ctx, phone, code, hash); err != nil {
		return classifyLoginError(err)
	}
	return nil
}

func (s *gotdLoginSession) Password(ctx context.Context, password []byte) error {
	if _, err := s.client.Auth().PasswordWith(ctx, auth.PasswordHashFor(password)); err != nil {
		return classifyLoginError(err)
	}
	return nil
}

func (s *gotdLoginSession) Self(ctx context.Context) (int64, string, error) {
	self, err := s.client.Self(ctx)
	if err != nil {
		return 0, "", classifyLoginError(err)
	}
	if self.Bot || self.Deleted {
		return 0, "", errors.New("Telegram authorization is not a regular user")
	}
	return self.ID, self.Phone, nil
}

func (s *gotdLoginSession) Session(ctx context.Context) ([]byte, error) {
	return s.storage.LoadSession(ctx)
}

func (s *gotdLoginSession) LogOut(ctx context.Context) error {
	if _, err := s.client.API().AuthLogOut(ctx); err != nil {
		return classifyLoginError(err)
	}
	return nil
}

// classifyLoginError maps gotd/Telegram errors to the normalized login errors,
// keeping the original error in the chain for classification.
func classifyLoginError(err error) error {
	if err == nil {
		return nil
	}
	if wait, ok := tgerr.AsFloodWait(err); ok {
		return &loginFloodWaitError{wait: wait, cause: err}
	}
	var netErr net.Error
	switch {
	case errors.Is(err, errLoginPasswordNeeded), errors.Is(err, errLoginInvalidCode),
		errors.Is(err, errLoginInvalidPassword), errors.Is(err, errLoginCodeExpired),
		errors.Is(err, errLoginUnavailable):
		return err
	case errors.Is(err, auth.ErrPasswordAuthNeeded), is2FARequired(err):
		return fmt.Errorf("%w: %w", errLoginPasswordNeeded, err)
	case errors.Is(err, auth.ErrPasswordInvalid), tgerr.Is(err, "PASSWORD_HASH_INVALID"):
		return fmt.Errorf("%w: %w", errLoginInvalidPassword, err)
	case tgerr.Is(err, "PHONE_CODE_INVALID", "PHONE_CODE_EMPTY"):
		return fmt.Errorf("%w: %w", errLoginInvalidCode, err)
	case tgerr.Is(err, "PHONE_CODE_EXPIRED"):
		return fmt.Errorf("%w: %w", errLoginCodeExpired, err)
	case errors.As(err, &netErr):
		return fmt.Errorf("%w: %w", errLoginUnavailable, err)
	default:
		return err
	}
}
