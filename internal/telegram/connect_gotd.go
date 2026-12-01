package telegram

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/gotd/td/session"
	gotd "github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/telegram/dcs"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/kraconst/GO_server/internal/config"
	"github.com/kraconst/GO_server/internal/domain"
)

// gotdLoginDriver implements loginDriver with gotd/td.
type gotdLoginDriver struct {
	apiID    int
	apiHash  string
	resolver dcs.Resolver
}

func newGotdLoginDriver(cfg config.TelegramConfig) (*gotdLoginDriver, error) {
	driver := &gotdLoginDriver{apiID: cfg.APIID, apiHash: strings.TrimSpace(cfg.APIHash)}
	if address := strings.TrimSpace(cfg.Proxy); address != "" {
		dialer, err := createProxyDialer(address)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid Telegram proxy configuration", domain.ErrValidation)
		}
		driver.resolver = dcs.Plain(dcs.PlainOptions{Dial: dialer})
	}
	return driver, nil
}

// Login runs fn on a fresh in-memory session with an update dispatcher, which
// QR login needs to observe updateLoginToken.
func (d *gotdLoginDriver) Login(ctx context.Context, fn func(context.Context, loginSession) error) error {
	storage := &session.StorageMemory{}
	dispatcher := tg.NewUpdateDispatcher()
	loggedIn := qrlogin.OnLoginToken(dispatcher)
	client := gotd.NewClient(d.apiID, d.apiHash, gotd.Options{
		SessionStorage: storage,
		UpdateHandler:  dispatcher,
		Resolver:       d.resolver,
		DialTimeout:    syncRPCTimeout,
	})
	var completed bool
	err := runClient(ctx, client, func(ctx context.Context) error {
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
		Resolver:       d.resolver,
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
// keeping the original error in the chain for server logs.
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
