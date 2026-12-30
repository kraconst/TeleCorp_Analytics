package config

import (
	"net/url"
	"strings"
)

func maskSecret(s string) string {
	if strings.TrimSpace(s) != "" {
		return "[REDACTED]"
	}
	return "[EMPTY]"
}

func maskBytes(b []byte) string {
	if len(b) > 0 {
		return "[REDACTED]"
	}
	return "[EMPTY]"
}

func maskProxyURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "[EMPTY]"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "[REDACTED]"
	}
	if u.User != nil {
		u.User = url.UserPassword("REDACTED", "REDACTED")
	}
	return u.String()
}
