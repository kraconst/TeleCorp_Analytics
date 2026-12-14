package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/url"
	"strings"
	"time"

	"github.com/kraconst/GO_server/internal/config"
	"github.com/kraconst/GO_server/internal/usecase"
)

const smtpTimeout = 10 * time.Second

type smtpEmailSender struct {
	settings config.EmailConfig
}

func newSMTPEmailSender(settings config.EmailConfig) usecase.EmailVerificationSender {
	if !settings.Configured() {
		return nil
	}
	return &smtpEmailSender{settings: settings}
}

func (s *smtpEmailSender) SendRegistrationCode(ctx context.Context, email, code string) error {
	body := "Код подтверждения TeleCorp Analytics: " + code + "\r\n\r\nКод действует 10 минут."
	return s.send(ctx, email, "Подтверждение email в TeleCorp Analytics", body)
}

func (s *smtpEmailSender) SendEmployeeInvitation(ctx context.Context, email, token string) error {
	link := *s.settings.PublicBaseURL
	link.Fragment = url.Values{"invite": {token}}.Encode()
	body := "Вас пригласили в TeleCorp Analytics. Чтобы принять приглашение, откройте ссылку:\r\n\r\n" + link.String() +
		"\r\n\r\nСсылка действует 24 часа."
	return s.send(ctx, email, "Приглашение в TeleCorp Analytics", body)
}

func (s *smtpEmailSender) send(ctx context.Context, recipient, subject, body string) error {
	address, err := mail.ParseAddress(recipient)
	if err != nil || address.Address != recipient || address.Name != "" || strings.ContainsAny(recipient, "\r\n") {
		return errors.New("invalid SMTP recipient")
	}
	message, err := encodeEmail(s.settings.SMTPFrom, *address, subject, body)
	if err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(s.settings.SMTPAddr)
	if err != nil {
		return errors.New("invalid SMTP server address")
	}

	ctx, cancel := context.WithTimeout(ctx, smtpTimeout)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", s.settings.SMTPAddr)
	if err != nil {
		return smtpFailure(ctx, "connection")
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return smtpFailure(ctx, "deadline setup")
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if s.settings.SMTPAllowLocalInsecure {
		remote, ok := conn.RemoteAddr().(*net.TCPAddr)
		if !ok || !remote.IP.IsLoopback() || s.settings.SMTPUsername != "" || s.settings.SMTPPassword != "" {
			return errors.New("unencrypted SMTP requires a loopback connection without credentials")
		}
	}

	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return smtpFailure(ctx, "greeting")
	}
	if !s.settings.SMTPAllowLocalInsecure {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return smtpFailure(ctx, "STARTTLS negotiation")
		}
		if err := client.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
			return smtpFailure(ctx, "STARTTLS handshake")
		}
		if s.settings.SMTPUsername != "" {
			auth := smtp.PlainAuth("", s.settings.SMTPUsername, s.settings.SMTPPassword, host)
			if err := client.Auth(auth); err != nil {
				return smtpFailure(ctx, "authentication")
			}
		}
	}
	if err := client.Mail(s.settings.SMTPFrom); err != nil {
		return smtpFailure(ctx, "sender acceptance")
	}
	if err := client.Rcpt(recipient); err != nil {
		return smtpFailure(ctx, "recipient acceptance")
	}
	data, err := client.Data()
	if err != nil {
		return smtpFailure(ctx, "DATA request")
	}
	if _, err := data.Write(message); err != nil {
		return smtpFailure(ctx, "message transfer")
	}
	if err := data.Close(); err != nil {
		return smtpFailure(ctx, "message acceptance")
	}
	// DATA was accepted. A later QUIT failure cannot make the delivery fail.
	_ = client.Quit()
	return nil
}

func encodeEmail(from string, to mail.Address, subject, body string) ([]byte, error) {
	var message bytes.Buffer
	sender := mail.Address{Name: "TeleCorp Analytics", Address: from}
	fmt.Fprintf(&message, "From: %s\r\nTo: %s\r\nSubject: %s\r\n", sender.String(), to.String(), mime.QEncoding.Encode("UTF-8", subject))
	message.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
	encoded := quotedprintable.NewWriter(&message)
	if _, err := io.WriteString(encoded, body); err != nil {
		return nil, errors.New("encode SMTP message")
	}
	if err := encoded.Close(); err != nil {
		return nil, errors.New("finish SMTP message encoding")
	}
	return message.Bytes(), nil
}

func smtpFailure(ctx context.Context, stage string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return fmt.Errorf("SMTP %s failed", stage)
}
