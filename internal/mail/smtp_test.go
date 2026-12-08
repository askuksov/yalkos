package mail_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/textproto"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/askuksov/yalkos/internal/config"
	ymail "github.com/askuksov/yalkos/internal/mail"
)

const (
	testUser = "mailer"
	testPass = "pa55-w0rd-xyz"
	testFrom = "Yalkos <yalkos@example.com>"
)

var testMsg = ymail.Message{To: "Ann <ann@example.org>", Subject: "Hello", Text: "Hi.\n", HTML: "<p>Hi.</p>\n"}

// newSender returns a sender for the fake server that trusts its certificate.
func newSender(f *fakeSMTP, mode config.SMTPTLS, user string) *ymail.SMTPSender {
	s := ymail.NewSMTPSender(config.SMTP{
		Host: "127.0.0.1", Port: f.port(), TLS: mode,
		Username: user, Password: testPass, From: testFrom,
	}, "app.example.com")
	ymail.SetTLSConfig(s, &tls.Config{RootCAs: f.cert.roots, MinVersion: tls.VersionTLS12})
	return s
}

// send runs one send with a 5 s limit and fails the test when an error the
// sender made carries the password.
func send(t *testing.T, s *ymail.SMTPSender) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := s.Send(ctx, testMsg)
	if err != nil && (strings.Contains(err.Error(), testPass) || strings.Contains(ymail.SafeError(err), testPass)) {
		t.Errorf("error carries the password: %v", err)
	}
	return err
}

func hasCommand(cmds []string, prefix string) bool {
	for _, c := range cmds {
		if strings.HasPrefix(strings.ToUpper(c), prefix) {
			return true
		}
	}
	return false
}

func TestSendStartTLS(t *testing.T) {
	f := (&fakeSMTP{t: t, cert: newTestCert(t), ext: []string{"STARTTLS", "AUTH PLAIN LOGIN"}, user: testUser, pass: testPass}).start()
	if err := send(t, newSender(f, config.SMTPStartTLS, testUser)); err != nil {
		t.Fatalf("Send: %v", err)
	}
	cmds := f.commands()
	if len(cmds) == 0 || cmds[0] != "EHLO app.example.com" {
		t.Errorf("first command = %q, want EHLO app.example.com", cmds)
	}
	iTLS, iAuth := -1, -1
	for i, c := range cmds {
		if c == "STARTTLS" && iTLS < 0 {
			iTLS = i
		}
		if strings.HasPrefix(c, "AUTH ") && iAuth < 0 {
			iAuth = i
		}
	}
	if iTLS < 0 || iAuth < iTLS {
		t.Fatalf("AUTH must follow STARTTLS: %q", cmds)
	}
	if !strings.HasPrefix(cmds[iAuth], "AUTH PLAIN") {
		t.Errorf("auth command = %q, want AUTH PLAIN", cmds[iAuth])
	}
	if !hasCommand(cmds, "MAIL FROM:<YALKOS@EXAMPLE.COM>") {
		t.Errorf("no MAIL FROM:<yalkos@example.com> in %q", cmds)
	}
	if !hasCommand(cmds, "RCPT TO:<ANN@EXAMPLE.ORG>") {
		t.Errorf("no RCPT TO:<ann@example.org> in %q", cmds)
	}
	if !hasCommand(cmds, "QUIT") {
		t.Errorf("no QUIT in %q", cmds)
	}
	for _, c := range []string{"AUTH", "MAIL", "RCPT", "DATA"} {
		if !f.encrypted(c) {
			t.Errorf("%s not sent over TLS", c)
		}
	}
	body := f.body()
	if !strings.Contains(body, "\r\nSubject: Hello\r\n") || !strings.HasPrefix(body, "From: \"Yalkos\" <yalkos@example.com>") {
		t.Errorf("DATA body:\n%s", body)
	}
}

func TestSendStartTLSRequired(t *testing.T) {
	f := (&fakeSMTP{t: t, cert: newTestCert(t), ext: []string{"AUTH PLAIN LOGIN"}, user: testUser, pass: testPass}).start()
	err := send(t, newSender(f, config.SMTPStartTLS, testUser))
	if err == nil {
		t.Fatal("Send succeeded without STARTTLS")
	}
	if !strings.Contains(ymail.SafeError(err), "STARTTLS") {
		t.Errorf("SafeError = %q, want it to name STARTTLS", ymail.SafeError(err))
	}
	if cmds := f.commands(); hasCommand(cmds, "MAIL") || hasCommand(cmds, "AUTH") {
		t.Errorf("commands after a refused upgrade: %q", cmds)
	}
}

func TestSendImplicitTLS(t *testing.T) {
	f := (&fakeSMTP{t: t, cert: newTestCert(t), implicitTLS: true, ext: []string{"AUTH PLAIN LOGIN"}, user: testUser, pass: testPass}).start()
	if err := send(t, newSender(f, config.SMTPImplicitTLS, testUser)); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if cmds := f.commands(); hasCommand(cmds, "STARTTLS") || !hasCommand(cmds, "AUTH PLAIN") {
		t.Errorf("commands = %q", cmds)
	}
	for _, c := range []string{"EHLO", "AUTH", "MAIL", "RCPT", "DATA"} {
		if !f.encrypted(c) {
			t.Errorf("%s not sent over TLS", c)
		}
	}
	if !strings.Contains(f.body(), "Subject: Hello") {
		t.Errorf("DATA body:\n%s", f.body())
	}
}

func TestSendLoginAuth(t *testing.T) {
	f := (&fakeSMTP{t: t, cert: newTestCert(t), ext: []string{"STARTTLS", "AUTH LOGIN"}, user: testUser, pass: testPass}).start()
	if err := send(t, newSender(f, config.SMTPStartTLS, testUser)); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if cmds := f.commands(); !hasCommand(cmds, "AUTH LOGIN") || !hasCommand(cmds, "MAIL FROM:") {
		t.Errorf("commands = %q", cmds)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.authUser != testUser || f.authPass != testPass {
		t.Errorf("LOGIN credentials = %q / %q", f.authUser, f.authPass)
	}
}

func TestSendNoSupportedAuth(t *testing.T) {
	f := (&fakeSMTP{t: t, cert: newTestCert(t), ext: []string{"STARTTLS", "AUTH CRAM-MD5"}, user: testUser, pass: testPass}).start()
	err := send(t, newSender(f, config.SMTPStartTLS, testUser))
	if err == nil {
		t.Fatal("Send succeeded without a usable mechanism")
	}
	if got := ymail.SafeError(err); !strings.Contains(got, "server offers no supported authentication (PLAIN, LOGIN)") {
		t.Errorf("SafeError = %q", got)
	}
	if cmds := f.commands(); hasCommand(cmds, "AUTH") || hasCommand(cmds, "MAIL") {
		t.Errorf("commands = %q", cmds)
	}
}

func TestSendNoAuthWhenNoUsername(t *testing.T) {
	f := (&fakeSMTP{t: t, cert: newTestCert(t), ext: []string{"AUTH PLAIN LOGIN"}}).start()
	if err := send(t, newSender(f, config.SMTPNoTLS, "")); err != nil {
		t.Fatalf("Send: %v", err)
	}
	cmds := f.commands()
	if hasCommand(cmds, "AUTH") || hasCommand(cmds, "STARTTLS") {
		t.Errorf("commands = %q", cmds)
	}
	if !hasCommand(cmds, "DATA") || !strings.Contains(f.body(), "Subject: Hello") {
		t.Errorf("message not delivered: %q", cmds)
	}
}

func TestSendBadCertificate(t *testing.T) {
	f := (&fakeSMTP{t: t, cert: newTestCert(t), implicitTLS: true, ext: []string{"AUTH PLAIN LOGIN"}, user: testUser, pass: testPass}).start()
	s := newSender(f, config.SMTPImplicitTLS, testUser)
	// A certificate of another server: the fake's own is not among the roots.
	ymail.SetTLSConfig(s, &tls.Config{RootCAs: newTestCert(t).roots, MinVersion: tls.VersionTLS12})
	err := send(t, s)
	if err == nil {
		t.Fatal("Send trusted an unknown certificate")
	}
	if got := ymail.SafeError(err); !strings.Contains(got, "certificate") {
		t.Errorf("SafeError = %q, want it to mention the certificate", got)
	}
	if cmds := f.commands(); len(cmds) != 0 {
		t.Errorf("commands = %q", cmds)
	}
}

func TestSendContextDeadline(t *testing.T) {
	f := (&fakeSMTP{t: t, cert: newTestCert(t), stall: true}).start()
	s := newSender(f, config.SMTPStartTLS, testUser)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := s.Send(ctx, testMsg)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("Send succeeded against a stalled server")
	}
	if elapsed > 2*time.Second {
		t.Errorf("Send took %v, want about 200ms", elapsed)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v, want it to wrap context.DeadlineExceeded", err)
	}
}

func TestSendContextCanceled(t *testing.T) {
	f := (&fakeSMTP{t: t, cert: newTestCert(t), stall: true}).start()
	s := newSender(f, config.SMTPStartTLS, testUser)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	err := s.Send(ctx, testMsg)
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("Send = %v after %v, want an error soon after cancel", err, time.Since(start))
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want it to wrap context.Canceled", err)
	}
}

func TestSendRejectsBadMessage(t *testing.T) {
	f := (&fakeSMTP{t: t, cert: newTestCert(t), ext: []string{"AUTH PLAIN"}}).start()
	s := newSender(f, config.SMTPNoTLS, "")
	bad := testMsg
	bad.Subject = "Hi\r\nBcc: x@y.z"
	if err := s.Send(context.Background(), bad); !errors.Is(err, ymail.ErrHeader) {
		t.Errorf("Send = %v, want ErrHeader", err)
	}
	if cmds := f.commands(); len(cmds) != 0 {
		t.Errorf("connected for a message that cannot be built: %q", cmds)
	}
}

func TestSendDotLines(t *testing.T) {
	f := (&fakeSMTP{t: t, cert: newTestCert(t)}).start()
	s := newSender(f, config.SMTPNoTLS, "")
	m := testMsg
	m.Text = "before\n.\n.x\n..y\nafter\n"
	if err := s.Send(context.Background(), m); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if body := f.body(); !strings.Contains(body, "\r\nbefore\r\n.\r\n.x\r\n..y\r\nafter\r\n") {
		t.Errorf("lines starting with a dot changed on the way:\n%s", body)
	}
}

func TestSafeErrorHidesPassword(t *testing.T) {
	t.Run("server reply kept", func(t *testing.T) {
		f := (&fakeSMTP{t: t, cert: newTestCert(t), ext: []string{"STARTTLS", "AUTH PLAIN"},
			user: testUser, pass: "other", authFail: "535 bad password s3cret"}).start()
		err := send(t, newSender(f, config.SMTPStartTLS, testUser))
		if err == nil {
			t.Fatal("Send succeeded with wrong credentials")
		}
		if got := ymail.SafeError(err); !strings.Contains(got, "535 bad password s3cret") {
			t.Errorf("SafeError = %q, want the server reply", got)
		}
		if hasCommand(f.commands(), "MAIL") {
			t.Error("MAIL sent after failed authentication")
		}
	})

	// Every failure the sender reports, collected: none may carry the password.
	cert := newTestCert(t)
	var errs []error
	collect := func(f *fakeSMTP, mode config.SMTPTLS, roots *x509.CertPool) {
		s := newSender(f.start(), mode, testUser)
		if roots != nil {
			ymail.SetTLSConfig(s, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12})
		}
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		errs = append(errs, s.Send(ctx, testMsg))
	}
	collect(&fakeSMTP{t: t, cert: cert, ext: []string{"STARTTLS", "AUTH PLAIN"}, user: testUser, pass: "other"}, config.SMTPStartTLS, nil)
	collect(&fakeSMTP{t: t, cert: cert, ext: []string{"STARTTLS", "AUTH LOGIN"}, user: testUser, pass: "other"}, config.SMTPStartTLS, nil)
	collect(&fakeSMTP{t: t, cert: cert, ext: []string{"AUTH PLAIN"}}, config.SMTPStartTLS, nil)
	collect(&fakeSMTP{t: t, cert: cert, ext: []string{"STARTTLS", "AUTH CRAM-MD5"}}, config.SMTPStartTLS, nil)
	collect(&fakeSMTP{t: t, cert: cert, implicitTLS: true}, config.SMTPImplicitTLS, newTestCert(t).roots)
	collect(&fakeSMTP{t: t, cert: cert, stall: true}, config.SMTPNoTLS, nil)

	// Nothing listens on a port just closed: connect error.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	s := ymail.NewSMTPSender(config.SMTP{Host: "127.0.0.1", Port: port, TLS: config.SMTPNoTLS,
		Username: testUser, Password: testPass, From: testFrom}, "app.example.com")
	errs = append(errs, s.Send(context.Background(), testMsg))

	for i, err := range errs {
		if err == nil {
			t.Errorf("case %d: no error", i)
			continue
		}
		for _, text := range []string{err.Error(), ymail.SafeError(err), fmt.Sprintf("%+v", err)} {
			if strings.Contains(text, testPass) {
				t.Errorf("case %d: error carries the password: %q", i, text)
			}
		}
	}
}

func TestSafeError(t *testing.T) {
	reply := &textproto.Error{Code: 535, Msg: "5.7.8 Authentication failed"}
	long := strings.Repeat("é", 400)
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, ""},
		{"smtp reply", reply, "535 5.7.8 Authentication failed"},
		{"wrapped reply", fmt.Errorf("smtp auth: %w", reply), "smtp auth: 535 5.7.8 Authentication failed"},
		{"multiline reply", &textproto.Error{Code: 554, Msg: "5.7.1 rejected\nsee https://help.example"},
			"554 5.7.1 rejected see https://help.example"},
		{"control chars", errors.New("bad\x00 \x1b[31mred\r\nnext\tcol\x7f"), "bad [31mred next col"},
		{"invalid utf-8", errors.New("a\xffb"), "a\uFFFDb"},
		{"format chars", errors.New("ok\u202Edab\u200Bx\uFEFF"), "okdabx"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ymail.SafeError(c.err); got != c.want {
				t.Errorf("SafeError = %q, want %q", got, c.want)
			}
		})
	}
	t.Run("bounded", func(t *testing.T) {
		got := ymail.SafeError(errors.New(long))
		if n := utf8.RuneCountInString(got); n != 300 {
			t.Errorf("SafeError has %d runes, want 300", n)
		}
		if !utf8.ValidString(got) {
			t.Error("SafeError cut a rune")
		}
	})
}

func TestLoginAuth(t *testing.T) {
	a := ymail.NewLoginAuth("u", "p")
	if _, _, err := a.Start(&smtp.ServerInfo{Name: "mail.example.com", TLS: false}); err == nil {
		t.Error("LOGIN started over an unencrypted connection to a remote host")
	}
	for _, info := range []*smtp.ServerInfo{{Name: "mail.example.com", TLS: true}, {Name: "localhost"}, {Name: "127.0.0.1"}} {
		proto, initial, err := a.Start(info)
		if err != nil || proto != "LOGIN" || initial != nil {
			t.Errorf("Start(%+v) = %q, %q, %v", info, proto, initial, err)
		}
	}
	exchanges := [][]struct {
		challenge string
		want      string
	}{
		{{"Username:", "u"}, {"Password:", "p"}},
		{{"username", "u"}, {"password", "p"}},   // lower-case prompts
		{{"Password:", "p"}, {"Username:", "u"}}, // recognised prompts win over order
		{{"User Name:", "u"}, {"Pass:", "p"}},    // unknown prompts: by step
		{{"", "u"}, {"", "p"}},
	}
	for _, ex := range exchanges {
		a := ymail.NewLoginAuth("u", "p")
		if _, _, err := a.Start(&smtp.ServerInfo{Name: "localhost"}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		for _, s := range ex {
			got, err := a.Next([]byte(s.challenge), true)
			if err != nil || string(got) != s.want {
				t.Errorf("Next(%q) = %q, %v; want %q", s.challenge, got, err, s.want)
			}
		}
		if _, err := a.Next([]byte("What?"), true); err == nil {
			t.Error("Next(third unknown prompt) succeeded")
		}
		if got, err := a.Next(nil, false); got != nil || err != nil {
			t.Errorf("Next(done) = %q, %v", got, err)
		}
	}
}
