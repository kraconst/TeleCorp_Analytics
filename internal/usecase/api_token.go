package usecase

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
)

// Ограничения API-токенов (RFC 10).
const (
	DefaultAPITokenMaxTTL = 90 * 24 * time.Hour
	DefaultAPITokenTTL    = 30 * 24 * time.Hour
	MaxActiveAPITokens    = 10
)

const (
	apiTokenPrefix        = "tca_"
	apiTokenRandomBytes   = 32
	maxAPITokenNameLength = 128
	apiTokenTouchInterval = time.Minute
	apiTokenTouchTimeout  = time.Second
)

// Strict отклоняет другие записи тех же байтов.
var apiTokenEncoding = base64.RawURLEncoding.Strict()

// APITokenOptions — настройки токенов. Неположительный MaxTTL заменяется на DefaultAPITokenMaxTTL.
type APITokenOptions struct {
	MaxTTL time.Duration
}

// APITokenUsecase выпускает, показывает, отзывает и проверяет персональные API-токены для MCP.
type APITokenUsecase struct {
	repo   APITokenRepository
	maxTTL time.Duration
	now    func() time.Time
}

// NewAPITokenUsecase создаёт usecase. Если repo равен nil, все методы возвращают ErrUnavailable.
func NewAPITokenUsecase(repo APITokenRepository, opts APITokenOptions) *APITokenUsecase {
	if isNilDependency(repo) {
		repo = nil
	}
	if opts.MaxTTL <= 0 {
		opts.MaxTTL = DefaultAPITokenMaxTTL
	}
	return &APITokenUsecase{repo: repo, maxTTL: opts.MaxTTL, now: time.Now}
}

// Create выпускает токен для самого вызывающего и возвращает его метаданные и секрет. Секрет нигде
// не сохраняется, получить его повторно нельзя. Если expiresInDays равен nil, токен действует
// DefaultAPITokenTTL, но не дольше MaxTTL. Превышен лимит активных токенов → ErrConflict.
func (u *APITokenUsecase) Create(ctx context.Context, claims domain.AuthClaims, name string, expiresInDays *int) (*domain.APIToken, string, error) {
	if _, err := u.ownerFilter(claims); err != nil {
		return nil, "", err
	}
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxAPITokenNameLength || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
		return nil, "", fmt.Errorf("%w: token name must contain between 1 and %d characters", domain.ErrValidation, maxAPITokenNameLength)
	}
	ttl, err := u.ttl(expiresInDays)
	if err != nil {
		return nil, "", err
	}

	random := make([]byte, apiTokenRandomBytes)
	if _, err := rand.Read(random); err != nil {
		return nil, "", fmt.Errorf("generate API token: %w", err)
	}
	secret := apiTokenPrefix + apiTokenEncoding.EncodeToString(random)
	token := &domain.APIToken{
		CompanyID: claims.CompanyID,
		UserID:    claims.UserID,
		Name:      name,
		TokenHash: hashAPIToken(secret),
		// PostgreSQL хранит микросекунды: ответ должен совпадать с сохранённым значением.
		ExpiresAt: u.now().UTC().Add(ttl).Truncate(time.Microsecond),
	}
	if err := u.repo.CreateWithinLimit(ctx, token, MaxActiveAPITokens); err != nil {
		return nil, "", fmt.Errorf("create API token: %w", err)
	}
	token.TokenHash = ""
	return token, secret, nil
}

// List возвращает owner токены всей компании, manager — только его собственные.
func (u *APITokenUsecase) List(ctx context.Context, claims domain.AuthClaims) ([]domain.APIToken, error) {
	userID, err := u.ownerFilter(claims)
	if err != nil {
		return nil, err
	}
	tokens, err := u.repo.ListByCompany(ctx, claims.CompanyID, userID)
	if err != nil {
		return nil, fmt.Errorf("list API tokens: %w", err)
	}
	if tokens == nil {
		tokens = make([]domain.APIToken, 0)
	}
	return tokens, nil
}

// Revoke отзывает токен; повторный отзыв успешен. Owner может отозвать любой токен компании, для
// manager чужой токен → ErrNotFound.
func (u *APITokenUsecase) Revoke(ctx context.Context, claims domain.AuthClaims, tokenID int64) error {
	userID, err := u.ownerFilter(claims)
	if err != nil {
		return err
	}
	if tokenID <= 0 {
		return fmt.Errorf("%w: invalid token id", domain.ErrValidation)
	}
	if err := u.repo.Revoke(ctx, claims.CompanyID, tokenID, userID); err != nil {
		return fmt.Errorf("revoke API token: %w", err)
	}
	return nil
}

// Authenticate проверяет секрет и возвращает права, построенные по текущим данным пользователя, и ID
// токена. Любая причина отказа → ErrInvalidCredentials без подробностей; сбой БД возвращается как
// другая ошибка.
func (u *APITokenUsecase) Authenticate(ctx context.Context, secret string) (domain.AuthClaims, int64, error) {
	if u.repo == nil {
		return domain.AuthClaims{}, 0, domain.ErrUnavailable
	}
	if !validAPITokenFormat(secret) {
		return domain.AuthClaims{}, 0, domain.ErrInvalidCredentials
	}
	identity, err := u.repo.GetIdentityByHash(ctx, hashAPIToken(secret))
	if errors.Is(err, domain.ErrNotFound) {
		return domain.AuthClaims{}, 0, domain.ErrInvalidCredentials
	}
	if err != nil {
		return domain.AuthClaims{}, 0, fmt.Errorf("authenticate API token: %w", err)
	}
	now := u.now()
	if identity == nil || !apiTokenAllowed(*identity, now) {
		return domain.AuthClaims{}, 0, domain.ErrInvalidCredentials
	}
	u.touch(ctx, *identity, now)
	return domain.AuthClaims{
		UserID:     identity.UserID,
		CompanyID:  identity.UserCompanyID,
		Role:       identity.Role,
		EmployeeID: identity.EmployeeID,
	}, identity.TokenID, nil
}

// ownerFilter проверяет вызывающего и возвращает фильтр по владельцу токенов: nil для owner (вся
// компания), собственный ID для manager. Без реального пользователя (dev-режим) доступа нет.
func (u *APITokenUsecase) ownerFilter(claims domain.AuthClaims) (*int64, error) {
	if u.repo == nil {
		return nil, domain.ErrUnavailable
	}
	if claims.UserID <= 0 || claims.CompanyID <= 0 {
		return nil, domain.ErrForbidden
	}
	switch claims.Role {
	case domain.RoleOwner:
		return nil, nil
	case domain.RoleManager:
		return &claims.UserID, nil
	default:
		return nil, domain.ErrForbidden
	}
}

func (u *APITokenUsecase) ttl(days *int) (time.Duration, error) {
	const day = 24 * time.Hour
	if days == nil {
		return min(DefaultAPITokenTTL, u.maxTTL), nil
	}
	// Сравнение в днях: умножение до проверки переполнилось бы на больших значениях.
	if maxDays := int64(u.maxTTL / day); *days < 1 || int64(*days) > maxDays {
		return 0, fmt.Errorf("%w: expires_in_days must be between 1 and %d", domain.ErrValidation, maxDays)
	}
	return time.Duration(*days) * day, nil
}

// touch отмечает использование токена. Сбой не мешает запросу и только логируется.
func (u *APITokenUsecase) touch(ctx context.Context, identity domain.APITokenIdentity, now time.Time) {
	if identity.LastUsedAt != nil && now.Sub(*identity.LastUsedAt) < apiTokenTouchInterval {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, apiTokenTouchTimeout)
	defer cancel()
	if err := u.repo.TouchLastUsed(ctx, identity.CompanyID, identity.TokenID); err != nil {
		slog.Warn("API token last use was not recorded", "company_id", identity.CompanyID, "token_id", identity.TokenID, "error", err)
	}
}

// apiTokenAllowed решает, даёт ли токен доступ при текущем состоянии его владельца.
func apiTokenAllowed(identity domain.APITokenIdentity, now time.Time) bool {
	if identity.RevokedAt != nil || !identity.ExpiresAt.After(now) || identity.UserCompanyID != identity.CompanyID {
		return false
	}
	if identity.Role != domain.RoleOwner && identity.Role != domain.RoleManager {
		return false
	}
	if identity.EmployeeID == nil {
		return identity.Role == domain.RoleOwner
	}
	return *identity.EmployeeID > 0 && identity.EmployeeActive != nil && *identity.EmployeeActive
}

func validAPITokenFormat(secret string) bool {
	if len(secret) != len(apiTokenPrefix)+apiTokenEncoding.EncodedLen(apiTokenRandomBytes) {
		return false
	}
	encoded, ok := strings.CutPrefix(secret, apiTokenPrefix)
	if !ok {
		return false
	}
	// Декодер пропускает переводы строк, поэтому проверяется и число байтов.
	random, err := apiTokenEncoding.DecodeString(encoded)
	return err == nil && len(random) == apiTokenRandomBytes
}

func hashAPIToken(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}
