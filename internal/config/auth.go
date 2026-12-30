package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Значения конфигурации MCP и API-токенов (RFC 10, этап B).
const (
	DefaultAPITokenMaxTTL = 90 * 24 * time.Hour
	// MinAPITokenMaxTTL — нижняя граница API_TOKEN_MAX_TTL: срок токена задаётся целыми днями.
	MinAPITokenMaxTTL = 24 * time.Hour
)

// MCPConfig — настройки MCP-сервера и API-токенов (RFC 10, этап B). Серверный AI-ключ не нужен.
type MCPConfig struct {
	Enabled bool
	// AllowedOrigins — допустимые значения заголовка Origin. Пустой список отклоняет любой
	// запрос с Origin; обычные MCP-клиенты этот заголовок не шлют.
	AllowedOrigins []string
	// TokenMaxTTL — наибольший срок действия API-токена.
	TokenMaxTTL time.Duration
}

type AuthConfig struct {
	JWTSecret          string
	JWTTTL             time.Duration
	Required           bool
	CORSAllowedOrigins []string
}

func (c AuthConfig) String() string {
	return fmt.Sprintf("{JWTSecret:%s JWTTTL:%s Required:%t CORSAllowedOrigins:%v}",
		maskSecret(c.JWTSecret), c.JWTTTL, c.Required, c.CORSAllowedOrigins)
}

func (c AuthConfig) GoString() string {
	return fmt.Sprintf("config.AuthConfig{JWTSecret:%q, JWTTTL:%d, Required:%t, CORSAllowedOrigins:%#v}",
		maskSecret(c.JWTSecret), int64(c.JWTTTL), c.Required, c.CORSAllowedOrigins)
}

// loadMCP читает MCP_* и API_TOKEN_MAX_TTL. Ошибка перечисляет все некорректные переменные.
func loadMCP() (MCPConfig, error) {
	var errs []error
	enabled := true
	if raw := strings.TrimSpace(os.Getenv("MCP_ENABLED")); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			errs = append(errs, errors.New("config: MCP_ENABLED must be a boolean"))
		}
		enabled = value
	}
	var origins []string
	if raw := strings.TrimSpace(os.Getenv("MCP_ALLOWED_ORIGINS")); raw != "" {
		var err error
		if origins, err = parseOrigins("MCP_ALLOWED_ORIGINS", raw); err != nil {
			errs = append(errs, err)
		}
	}
	maxTTL, err := positiveDurationEnv("API_TOKEN_MAX_TTL", DefaultAPITokenMaxTTL)
	if err != nil {
		errs = append(errs, err)
	} else if maxTTL < MinAPITokenMaxTTL {
		errs = append(errs, errors.New("config: API_TOKEN_MAX_TTL must be at least 24h"))
	}
	if len(errs) > 0 {
		return MCPConfig{}, errors.Join(errs...)
	}
	return MCPConfig{Enabled: enabled, AllowedOrigins: origins, TokenMaxTTL: maxTTL}, nil
}

func loadAuth() (AuthConfig, error) {
	var cfg AuthConfig
	if raw := strings.TrimSpace(os.Getenv("AUTH_REQUIRED")); raw != "" {
		required, err := strconv.ParseBool(raw)
		if err != nil {
			return AuthConfig{}, errors.New("config: AUTH_REQUIRED must be a boolean")
		}
		cfg.Required = required
	}
	cfg.JWTSecret = strings.TrimSpace(os.Getenv("JWT_SECRET"))
	if cfg.Required && cfg.JWTSecret == "" {
		return AuthConfig{}, errors.New("config: JWT_SECRET is required when AUTH_REQUIRED=true")
	}
	if cfg.JWTSecret != "" && len(cfg.JWTSecret) < 32 {
		return AuthConfig{}, errors.New("config: JWT_SECRET must contain at least 32 bytes")
	}

	ttl, err := positiveDurationEnv("JWT_TTL", DefaultJWTTTL)
	if err != nil {
		return AuthConfig{}, err
	}
	if ttl < time.Second {
		return AuthConfig{}, errors.New("config: JWT_TTL must be at least 1s")
	}
	cfg.JWTTTL = ttl

	origins := strings.TrimSpace(os.Getenv("CORS_ALLOWED_ORIGINS"))
	if origins == "" {
		origins = DefaultCORSOrigin
	}
	cfg.CORSAllowedOrigins, err = parseOrigins("CORS_ALLOWED_ORIGINS", origins)
	if err != nil {
		return AuthConfig{}, err
	}
	return cfg, nil
}

// parseOrigins разбирает список HTTP(S) origin через запятую; key — имя переменной для ошибки.
func parseOrigins(key, list string) ([]string, error) {
	var origins []string
	for _, raw := range strings.Split(list, ",") {
		origin := strings.TrimSpace(raw)
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
			u.User != nil || u.Path != "" || u.ForceQuery || u.RawQuery != "" || strings.Contains(origin, "#") {
			return nil, fmt.Errorf("config: %s must be a comma-separated list of HTTP(S) origins", key)
		}
		origins = append(origins, origin)
	}
	return origins, nil
}
