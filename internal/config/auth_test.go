package config

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func clearAuthEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"AUTH_REQUIRED", "JWT_SECRET", "JWT_TTL", "CORS_ALLOWED_ORIGINS"} {
		t.Setenv(key, "")
	}
}

func TestLoadAuthDefaults(t *testing.T) {
	clearAuthEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	auth := cfg.Auth
	if auth.Required || auth.JWTSecret != "" || auth.JWTTTL != 24*time.Hour ||
		!reflect.DeepEqual(auth.CORSAllowedOrigins, []string{"http://localhost:5173"}) {
		t.Fatalf("unexpected auth defaults: %v", auth)
	}
}

func TestLoadAuthConfigMasksSecret(t *testing.T) {
	clearAuthEnv(t)
	const secret = "auth-config-test-secret-32-plus-bytes"
	t.Setenv("AUTH_REQUIRED", "true")
	t.Setenv("JWT_SECRET", secret)
	t.Setenv("JWT_TTL", "90m")
	t.Setenv("CORS_ALLOWED_ORIGINS", " https://portal.example.test, http://localhost:5173 ")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Auth.Required || cfg.Auth.JWTSecret != secret || cfg.Auth.JWTTTL != 90*time.Minute ||
		!reflect.DeepEqual(cfg.Auth.CORSAllowedOrigins, []string{"https://portal.example.test", "http://localhost:5173"}) {
		t.Fatalf("unexpected config: %v", cfg.Auth)
	}
	for _, format := range []string{"%v", "%+v", "%#v"} {
		out := fmt.Sprintf(format, cfg.Auth)
		if strings.Contains(out, secret) || !strings.Contains(out, "[REDACTED]") {
			t.Fatal("auth config did not redact JWT_SECRET")
		}
	}
}

func TestLoadAuthRejectsInvalidSettings(t *testing.T) {
	for _, test := range []struct {
		key, value, want string
	}{
		{"AUTH_REQUIRED", "true", "JWT_SECRET"},
		{"AUTH_REQUIRED", "nope", "AUTH_REQUIRED"},
		{"JWT_SECRET", "short-test-key", "JWT_SECRET"},
		{"JWT_TTL", "-1s", "JWT_TTL"},
		{"JWT_TTL", "500ms", "JWT_TTL"},
		{"CORS_ALLOWED_ORIGINS", "*", "CORS_ALLOWED_ORIGINS"},
		{"CORS_ALLOWED_ORIGINS", "https://portal.example.test/path", "CORS_ALLOWED_ORIGINS"},
	} {
		t.Run(test.key+"="+test.value, func(t *testing.T) {
			clearAuthEnv(t)
			t.Setenv(test.key, test.value)
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected an error mentioning %s, got %v", test.want, err)
			}
		})
	}
}
