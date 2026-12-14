package config

import (
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/url"
	"os"
	"strconv"
	"strings"
)

type EmailConfig struct {
	SMTPAddr               string
	SMTPFrom               string
	SMTPUsername           string
	SMTPPassword           string
	PublicBaseURL          *url.URL
	SMTPAllowLocalInsecure bool
}

func (c EmailConfig) Configured() bool {
	return c.SMTPAddr != "" && c.SMTPFrom != "" && c.PublicBaseURL != nil
}

func (c EmailConfig) String() string {
	return fmt.Sprintf("EmailConfig{Configured:%t SMTPAllowLocalInsecure:%t}", c.Configured(), c.SMTPAllowLocalInsecure)
}

func (c EmailConfig) GoString() string { return c.String() }

func loadEmail() (EmailConfig, error) {
	cfg := EmailConfig{
		SMTPAddr:     strings.TrimSpace(os.Getenv("SMTP_ADDR")),
		SMTPFrom:     strings.TrimSpace(os.Getenv("SMTP_FROM")),
		SMTPUsername: strings.TrimSpace(os.Getenv("SMTP_USERNAME")),
		SMTPPassword: os.Getenv("SMTP_PASSWORD"),
	}
	if raw := strings.TrimSpace(os.Getenv("SMTP_ALLOW_LOCAL_INSECURE")); raw != "" {
		allow, err := strconv.ParseBool(raw)
		if err != nil {
			return EmailConfig{}, errors.New("config: SMTP_ALLOW_LOCAL_INSECURE must be a boolean")
		}
		cfg.SMTPAllowLocalInsecure = allow
	}
	base := strings.TrimSpace(os.Getenv("EMAIL_PUBLIC_BASE_URL"))
	if cfg.SMTPAddr == "" && cfg.SMTPFrom == "" && cfg.SMTPUsername == "" && cfg.SMTPPassword == "" &&
		base == "" && !cfg.SMTPAllowLocalInsecure {
		return EmailConfig{}, nil
	}
	host, port, err := net.SplitHostPort(cfg.SMTPAddr)
	if err != nil || !validEmailHost(host) || !validEmailPort(port) {
		return EmailConfig{}, errors.New("config: SMTP_ADDR must contain a host and numeric port")
	}
	if cfg.SMTPAllowLocalInsecure && !emailLoopbackHost(host) {
		return EmailConfig{}, errors.New("config: SMTP_ALLOW_LOCAL_INSECURE requires a loopback SMTP_ADDR")
	}
	if !validSenderAddress(cfg.SMTPFrom) {
		return EmailConfig{}, errors.New("config: SMTP_FROM must be a single email address")
	}
	if (cfg.SMTPUsername == "") != (cfg.SMTPPassword == "") ||
		strings.ContainsAny(cfg.SMTPUsername+cfg.SMTPPassword, "\x00\r\n") {
		return EmailConfig{}, errors.New("config: SMTP_USERNAME and SMTP_PASSWORD must be valid and set together")
	}
	if cfg.SMTPAllowLocalInsecure && cfg.SMTPUsername != "" {
		return EmailConfig{}, errors.New("config: SMTP credentials require TLS")
	}
	baseURL, err := url.Parse(base)
	if err != nil || baseURL == nil || baseURL.Opaque != "" || baseURL.User != nil || baseURL.RawQuery != "" || baseURL.ForceQuery ||
		strings.Contains(base, "#") || !validEmailHost(baseURL.Hostname()) || strings.HasSuffix(baseURL.Host, ":") ||
		(baseURL.Port() != "" && !validEmailPort(baseURL.Port())) {
		return EmailConfig{}, errors.New("config: EMAIL_PUBLIC_BASE_URL must be an absolute URL without credentials, query, or fragment")
	}
	if baseURL.Scheme != "https" && !(cfg.SMTPAllowLocalInsecure && baseURL.Scheme == "http" && emailLoopbackHost(baseURL.Hostname())) {
		return EmailConfig{}, errors.New("config: EMAIL_PUBLIC_BASE_URL requires HTTPS or explicitly enabled loopback HTTP")
	}
	cfg.PublicBaseURL = baseURL
	return cfg, nil
}

func emailLoopbackHost(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func validEmailHost(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	name := strings.TrimSuffix(host, ".")
	if len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, char := range label {
			if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-') {
				return false
			}
		}
	}
	return true
}

func validEmailPort(port string) bool {
	value, err := strconv.ParseUint(port, 10, 16)
	return err == nil && value != 0
}

func validSenderAddress(raw string) bool {
	if strings.ContainsAny(raw, "\r\n") {
		return false
	}
	address, err := mail.ParseAddress(raw)
	return err == nil && address.Address == raw && address.Name == ""
}
