package usecase

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

const (
	// Base64url of {"alg":"HS256","typ":"JWT"}. This service only accepts its own JWT format.
	jwtHeader = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9"
	maxJWTLen = 4096
)

var (
	errInvalidToken = errors.New("invalid access token")
	jwtEncoding     = base64.RawURLEncoding.Strict()
)

type JWT struct {
	key []byte
	ttl time.Duration
}

func NewJWT(secret string, ttl time.Duration) (*JWT, error) {
	if len(strings.TrimSpace(secret)) < 32 || ttl < time.Second {
		return nil, errors.New("JWT requires a secret of at least 32 bytes and a TTL of at least 1s")
	}
	return &JWT{key: []byte(secret), ttl: ttl}, nil
}

type jwtPayload struct {
	Subject    string          `json:"sub"`
	CompanyID  int64           `json:"company_id"`
	Role       domain.UserRole `json:"role"`
	EmployeeID *int64          `json:"employee_id"`
	ExpiresAt  int64           `json:"exp"`
	IssuedAt   int64           `json:"iat"`
}

func (j *JWT) issue(user domain.User) (string, error) {
	if len(j.key) == 0 {
		return "", errors.New("JWT signing key is not configured")
	}
	if !validAuthIdentity(user.ID, user.CompanyID, user.Role, user.EmployeeID) {
		return "", errors.New("invalid user identity for access token")
	}
	now := time.Now()
	payload, err := json.Marshal(jwtPayload{
		Subject:    strconv.FormatInt(user.ID, 10),
		CompanyID:  user.CompanyID,
		Role:       user.Role,
		EmployeeID: user.EmployeeID,
		ExpiresAt:  now.Add(j.ttl).Unix(),
		IssuedAt:   now.Unix(),
	})
	if err != nil {
		return "", err
	}
	input := jwtHeader + "." + jwtEncoding.EncodeToString(payload)
	return input + "." + jwtEncoding.EncodeToString(j.sign(input)), nil
}

func (j *JWT) Verify(token string) (domain.AuthClaims, error) {
	if j == nil || len(j.key) == 0 || len(token) > maxJWTLen {
		return domain.AuthClaims{}, errInvalidToken
	}
	header, rest, ok := strings.Cut(token, ".")
	if !ok || header != jwtHeader {
		return domain.AuthClaims{}, errInvalidToken
	}
	payload, signature, ok := strings.Cut(rest, ".")
	if !ok || len(signature) != jwtEncoding.EncodedLen(sha256.Size) {
		return domain.AuthClaims{}, errInvalidToken
	}
	sig, err := jwtEncoding.DecodeString(signature)
	if err != nil || !hmac.Equal(sig, j.sign(header+"."+payload)) {
		return domain.AuthClaims{}, errInvalidToken
	}
	data, err := jwtEncoding.DecodeString(payload)
	if err != nil {
		return domain.AuthClaims{}, errInvalidToken
	}
	var claims jwtPayload
	if err := json.Unmarshal(data, &claims); err != nil {
		return domain.AuthClaims{}, errInvalidToken
	}
	now := time.Now().Unix()
	if claims.IssuedAt <= 0 || claims.IssuedAt > now || claims.ExpiresAt <= claims.IssuedAt || claims.ExpiresAt <= now {
		return domain.AuthClaims{}, errInvalidToken
	}
	userID, err := strconv.ParseInt(claims.Subject, 10, 64)
	if err != nil || !validAuthIdentity(userID, claims.CompanyID, claims.Role, claims.EmployeeID) {
		return domain.AuthClaims{}, errInvalidToken
	}
	return domain.AuthClaims{
		UserID: userID, CompanyID: claims.CompanyID, Role: claims.Role, EmployeeID: claims.EmployeeID,
	}, nil
}

func (j *JWT) sign(input string) []byte {
	mac := hmac.New(sha256.New, j.key)
	_, _ = mac.Write([]byte(input))
	return mac.Sum(nil)
}

func validAuthIdentity(userID, companyID int64, role domain.UserRole, employeeID *int64) bool {
	return userID > 0 && companyID > 0 && (role == domain.RoleOwner || role == domain.RoleManager) &&
		(employeeID == nil || *employeeID > 0)
}
