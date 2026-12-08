package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/askuksov/yalkos/internal/config"
)

// Sender delivers one message.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

const (
	// connectTimeout bounds the TCP connect plus, for implicit TLS, the handshake.
	connectTimeout = 10 * time.Second
	// sendTimeout bounds one whole send, from connect to QUIT.
	sendTimeout = 30 * time.Second
)

var (
	// ErrNoStartTLS is returned in STARTTLS mode when the server does not
	// offer the upgrade; nothing is sent in plain text then.
	ErrNoStartTLS = errors.New("server does not offer STARTTLS")
	// ErrNoAuth is returned when a username is set but the server offers
	// neither PLAIN nor LOGIN.
	ErrNoAuth = errors.New("server offers no supported authentication (PLAIN, LOGIN)")
)

// SMTPSender sends messages through the configured SMTP server, one
// connection per message.
type SMTPSender struct {
	cfg      config.SMTP
	heloName string
	// tlsConfig verifies the server; nil means the system roots. ServerName
	// defaults to the configured host either way.
	tlsConfig *tls.Config
}

// NewSMTPSender returns a sender for cfg that greets the server with
// heloName, the host name of the public URL ("localhost" when empty).
func NewSMTPSender(cfg config.SMTP, heloName string) *SMTPSender {
	if heloName == "" {
		heloName = "localhost"
	}
	return &SMTPSender{cfg: cfg, heloName: heloName}
}

// Send delivers m: connect (plain, implicit TLS or plain upgraded with a
// required STARTTLS), authenticate with PLAIN or else LOGIN when a username
// is set, then MAIL FROM the address of the configured From, RCPT TO the
// address of m.To and DATA. The connect takes at most 10 s and the whole
// send at most 30 s, both cut short by ctx. Errors name the failed step and
// carry the server reply or the network error, never the credentials; show
// them with SafeError.
func (s *SMTPSender) Send(ctx context.Context, m Message) (err error) {
	data, err := m.Bytes(s.cfg.From, time.Now())
	if err != nil {
		return err
	}
	// Bytes has parsed both addresses already.
	from, _ := mail.ParseAddress(s.cfg.From)
	to, _ := mail.ParseAddress(m.To)

	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline() // set by WithTimeout above
	defer func() {
		if err == nil {
			return
		}
		// A deadline or cancel shows up as an i/o error; say why as well. The
		// connection deadline can fire just before the context notices.
		ctxErr := ctx.Err()
		if ctxErr == nil && errors.Is(err, os.ErrDeadlineExceeded) && !time.Now().Before(deadline) {
			ctxErr = context.DeadlineExceeded
		}
		if ctxErr != nil && !errors.Is(err, ctxErr) {
			err = fmt.Errorf("%w (%w)", err, ctxErr)
		}
	}()

	conn, err := s.dial(ctx)
	if err != nil {
		return fmt.Errorf("smtp connect: %w", err)
	}
	_ = conn.SetDeadline(deadline)
	// A cancel before the deadline unblocks the pending read or write.
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()

	c, err := smtp.NewClient(conn, s.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp connect: %w", err)
	}
	defer func() { _ = c.Close() }()

	if err := c.Hello(s.heloName); err != nil {
		return fmt.Errorf("smtp EHLO: %w", err)
	}
	if s.cfg.TLS == config.SMTPStartTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return ErrNoStartTLS
		}
		if err := c.StartTLS(s.clientTLS()); err != nil {
			return fmt.Errorf("smtp STARTTLS: %w", err)
		}
	}
	if s.cfg.Username != "" {
		auth, err := s.auth(c)
		if err != nil {
			return err
		}
		if err := c.Auth(auth); err != nil {
			return fmt.Errorf("smtp AUTH: %w", err)
		}
	}
	if err := c.Mail(from.Address); err != nil {
		return fmt.Errorf("smtp MAIL FROM: %w", err)
	}
	if err := c.Rcpt(to.Address); err != nil {
		return fmt.Errorf("smtp RCPT TO: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("smtp DATA: %w", err)
	}
	if _, err := w.Write(data); err != nil {
		_ = w.Close()
		return fmt.Errorf("smtp DATA: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp DATA: %w", err)
	}
	// The server has accepted the message; a failed goodbye changes nothing.
	_ = c.Quit()
	return nil
}

// dial connects to the server, with TLS from the start in implicit TLS mode.
func (s *SMTPSender) dial(ctx context.Context) (net.Conn, error) {
	addr := net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port))
	d := &net.Dialer{Timeout: connectTimeout}
	if s.cfg.TLS == config.SMTPImplicitTLS {
		return (&tls.Dialer{NetDialer: d, Config: s.clientTLS()}).DialContext(ctx, "tcp", addr)
	}
	return d.DialContext(ctx, "tcp", addr)
}

// clientTLS returns the TLS settings for the server: the system roots unless
// set otherwise, the configured host as the name to verify, TLS 1.2 or later.
func (s *SMTPSender) clientTLS() *tls.Config {
	c := &tls.Config{}
	if s.tlsConfig != nil {
		c = s.tlsConfig.Clone()
	}
	if c.ServerName == "" {
		c.ServerName = s.cfg.Host
	}
	if c.MinVersion == 0 {
		c.MinVersion = tls.VersionTLS12
	}
	return c
}

// auth picks PLAIN when the server offers it, else LOGIN.
func (s *SMTPSender) auth(c *smtp.Client) (smtp.Auth, error) {
	_, params := c.Extension("AUTH")
	mechs := strings.Fields(strings.ToUpper(params))
	switch {
	case slices.Contains(mechs, "PLAIN"):
		return smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.Host), nil
	case slices.Contains(mechs, "LOGIN"):
		return &loginAuth{username: s.cfg.Username, password: s.cfg.Password}, nil
	}
	return nil, ErrNoAuth
}
