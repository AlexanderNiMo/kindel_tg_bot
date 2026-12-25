package mailer

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"

	"kindell_send_tg_bot/src/internal/config"
)

// ErrUnconfirmed means the final SMTP acknowledgement could not be read.
var ErrUnconfirmed = errors.New("SMTP acceptance unconfirmed")

type Sender struct {
	cfg    config.SMTP
	logger *slog.Logger
}

func newSender(cfg config.Config, logger *slog.Logger) (*Sender, error) {
	s := cfg.SMTP
	if strings.TrimSpace(s.Host) == "" || s.Port < 1 || s.Port > 65535 || s.Timeout <= 0 {
		return nil, errors.New("configure smtp.host, smtp.port and a positive smtp.timeout")
	}
	if _, err := mail.ParseAddress("<" + s.From + ">"); err != nil || strings.ContainsAny(s.From, "\r\n") {
		return nil, errors.New("smtp.from must be a single email address")
	}
	switch s.TLS {
	case "implicit", "starttls":
	case "none":
		if s.Username != "" || s.Password != "" {
			return nil, errors.New("SMTP authentication requires TLS")
		}
	default:
		return nil, errors.New("smtp.tls must be implicit, starttls or none")
	}
	if (s.Username == "") != (s.Password == "") {
		return nil, errors.New("configure both smtp.username and smtp.password for authentication")
	}
	return &Sender{cfg: s, logger: logger.With("component", "smtp")}, nil
}

func (s *Sender) From() string { return s.cfg.From }

func (s *Sender) Send(ctx context.Context, to string, books []Attachment) error {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port)))
	if err != nil {
		return s.failure(ctx, "connect", err)
	}
	closeConn := func() {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			s.logger.WarnContext(ctx, "Closing SMTP connection failed", "reason", failureReason(ctx, err))
		}
	}
	defer closeConn()
	// Closing the socket interrupts blocked SMTP calls when the bot shuts down.
	stop := context.AfterFunc(ctx, closeConn)
	defer stop()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return s.failure(ctx, "set_deadline", err)
	}
	tlsConfig := &tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12}
	transport := conn
	if s.cfg.TLS == "implicit" {
		transport = tls.Client(conn, tlsConfig)
	}
	client, err := smtp.NewClient(transport, s.cfg.Host)
	if err != nil {
		return s.failure(ctx, "greeting", err)
	}
	if s.cfg.TLS == "starttls" {
		if err := client.StartTLS(tlsConfig); err != nil {
			return s.failure(ctx, "starttls", err)
		}
	}
	if s.cfg.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.Host)); err != nil {
			return s.failure(ctx, "auth", err)
		}
	}
	limit := s.cfg.MaxAlbumBytes
	if len(books) > 1 {
		if ok, value := client.Extension("SIZE"); ok {
			if n, err := strconv.ParseInt(value, 10, 64); err == nil && n > 0 {
				limit = min(limit, n)
			}
		}
	}
	if err := client.Mail(s.cfg.From); err != nil {
		return s.failure(ctx, "mail_from", err)
	}
	if err := client.Rcpt(to); err != nil {
		return s.failure(ctx, "rcpt_to", err)
	}
	data, err := client.Data()
	if err != nil {
		return s.failure(ctx, "data", err)
	}
	var out io.Writer = data
	if len(books) > 1 {
		out = &limitedMessageWriter{out: data, remaining: limit}
	}
	if err := writeMessage(ctx, out, s.cfg.From, to, books); err != nil {
		return s.failure(ctx, "write_message", err) // Abort the connection before ending DATA.
	}
	if err := data.Close(); err != nil {
		var rejection *textproto.Error
		if errors.As(err, &rejection) {
			return s.failure(ctx, "acknowledgement", err)
		}
		return s.failure(ctx, "acknowledgement", errors.Join(ErrUnconfirmed, err))
	}
	// DATA was accepted. A failed QUIT cannot undo acceptance.
	if err := client.Quit(); err != nil {
		s.logger.WarnContext(ctx, "SMTP QUIT failed after acceptance", "stage", "quit", "reason", failureReason(ctx, err))
	}
	return nil
}
