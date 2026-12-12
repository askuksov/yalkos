package mail_test

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// testCert is a self-signed certificate for 127.0.0.1 and localhost.
type testCert struct {
	cert  tls.Certificate
	roots *x509.CertPool
}

func newTestCert(t testing.TB) testCert {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "fake smtp"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
		DNSNames:              []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	return testCert{
		cert:  tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf},
		roots: roots,
	}
}

// fakeSMTP is an in-process SMTP server on 127.0.0.1 that speaks just enough
// of the protocol for the sender: EHLO, STARTTLS, AUTH PLAIN and LOGIN, MAIL,
// RCPT, DATA, RSET, NOOP and QUIT. It records every command line and the
// DATA body.
type fakeSMTP struct {
	t testing.TB

	// Settings, fixed before start.
	cert        testCert
	implicitTLS bool     // TLS from the first byte
	ext         []string // EHLO extension lines; STARTTLS is hidden after the upgrade
	user, pass  string   // accepted credentials
	authFail    string   // reply to wrong credentials, default "535 5.7.8 Authentication failed"
	stall       bool     // accept connections and never answer

	ln net.Listener
	wg sync.WaitGroup

	mu       sync.Mutex
	conns    []net.Conn
	cmds     []string
	secure   []bool // per command: it arrived over TLS
	data     string
	authUser string
	authPass string
}

// start listens on a free 127.0.0.1 port and serves until the test ends.
func (f *fakeSMTP) start() *fakeSMTP {
	f.t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		f.t.Fatalf("listen: %v", err)
	}
	f.ln = ln
	f.t.Cleanup(func() {
		_ = ln.Close()
		f.mu.Lock()
		for _, c := range f.conns {
			_ = c.Close()
		}
		f.mu.Unlock()
		f.wg.Wait()
	})
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.conns = append(f.conns, c)
			f.mu.Unlock()
			f.wg.Add(1)
			go func() {
				defer f.wg.Done()
				defer func() { _ = c.Close() }()
				f.serve(c)
			}()
		}
	}()
	return f
}

func (f *fakeSMTP) port() int { return f.ln.Addr().(*net.TCPAddr).Port }

func (f *fakeSMTP) tlsConfig() *tls.Config {
	return &tls.Config{Certificates: []tls.Certificate{f.cert.cert}, MinVersion: tls.VersionTLS12}
}

func (f *fakeSMTP) commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cmds...)
}

// encrypted reports whether there was a command starting with prefix (upper
// case) and every such command arrived over TLS.
func (f *fakeSMTP) encrypted(prefix string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	found := false
	for i, c := range f.cmds {
		if strings.HasPrefix(strings.ToUpper(c), prefix) {
			if !f.secure[i] {
				return false
			}
			found = true
		}
	}
	return found
}

func (f *fakeSMTP) body() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.data
}

func (f *fakeSMTP) serve(raw net.Conn) {
	if f.stall {
		_, _ = raw.Read(make([]byte, 1)) // returns when the client or cleanup closes
		return
	}
	conn := raw
	secure := false
	if f.implicitTLS {
		tc := tls.Server(raw, f.tlsConfig())
		if err := tc.Handshake(); err != nil {
			return
		}
		conn, secure = tc, true
	}
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	reply := func(lines ...string) bool {
		for _, l := range lines {
			_, _ = w.WriteString(l + "\r\n")
		}
		return w.Flush() == nil
	}
	readLine := func() (string, bool) {
		l, err := r.ReadString('\n')
		if err != nil {
			return "", false
		}
		return strings.TrimRight(l, "\r\n"), true
	}

	if !reply("220 fake.test ESMTP ready") {
		return
	}
	for {
		line, ok := readLine()
		if !ok {
			return
		}
		f.mu.Lock()
		f.cmds = append(f.cmds, line)
		f.secure = append(f.secure, secure)
		f.mu.Unlock()

		verb, arg, _ := strings.Cut(line, " ")
		switch strings.ToUpper(verb) {
		case "EHLO", "HELO":
			lines := []string{"fake.test"}
			for _, e := range f.ext {
				if secure && e == "STARTTLS" {
					continue
				}
				lines = append(lines, e)
			}
			out := make([]string, len(lines))
			for i, l := range lines {
				sep := "-"
				if i == len(lines)-1 {
					sep = " "
				}
				out[i] = "250" + sep + l
			}
			if !reply(out...) {
				return
			}
		case "STARTTLS":
			if secure || !f.offers("STARTTLS") {
				reply("502 5.5.1 not offered")
				continue
			}
			if !reply("220 2.0.0 go ahead") {
				return
			}
			tc := tls.Server(raw, f.tlsConfig())
			if err := tc.Handshake(); err != nil {
				return
			}
			conn, secure = tc, true
			r = bufio.NewReader(conn)
			w = bufio.NewWriter(conn)
		case "AUTH":
			if !f.auth(arg, reply, readLine) {
				return
			}
		case "MAIL", "RCPT", "RSET", "NOOP":
			if !reply("250 2.1.0 ok") {
				return
			}
		case "DATA":
			if !reply("354 go ahead") {
				return
			}
			var b strings.Builder
			for {
				l, ok := readLine()
				if !ok {
					return
				}
				if l == "." {
					break
				}
				// Undo dot-stuffing: the client doubles a leading dot.
				l = strings.TrimPrefix(l, ".")
				b.WriteString(l + "\r\n")
			}
			f.mu.Lock()
			f.data = b.String()
			f.mu.Unlock()
			if !reply("250 2.0.0 queued") {
				return
			}
		case "QUIT":
			reply("221 2.0.0 bye")
			return
		default:
			if !reply("502 5.5.2 unknown command") {
				return
			}
		}
	}
}

// offers reports whether the EHLO answer lists the extension name.
func (f *fakeSMTP) offers(name string) bool {
	for _, e := range f.ext {
		if strings.EqualFold(strings.Fields(e)[0], name) {
			return true
		}
	}
	return false
}

// auth runs one AUTH exchange; it returns false when the connection is gone.
func (f *fakeSMTP) auth(arg string, reply func(...string) bool, readLine func() (string, bool)) bool {
	mech, initial, _ := strings.Cut(arg, " ")
	var user, pass string
	switch strings.ToUpper(mech) {
	case "PLAIN":
		if initial == "" {
			if !reply("334 ") {
				return false
			}
			l, ok := readLine()
			if !ok {
				return false
			}
			initial = l
		}
		raw, _ := base64.StdEncoding.DecodeString(initial)
		parts := strings.Split(string(raw), "\x00")
		if len(parts) == 3 {
			user, pass = parts[1], parts[2]
		}
	case "LOGIN":
		if !reply("334 " + base64.StdEncoding.EncodeToString([]byte("Username:"))) {
			return false
		}
		l, ok := readLine()
		if !ok {
			return false
		}
		u, _ := base64.StdEncoding.DecodeString(l)
		if !reply("334 " + base64.StdEncoding.EncodeToString([]byte("Password:"))) {
			return false
		}
		l, ok = readLine()
		if !ok {
			return false
		}
		p, _ := base64.StdEncoding.DecodeString(l)
		user, pass = string(u), string(p)
	default:
		return reply("504 5.5.4 mechanism not supported")
	}
	f.mu.Lock()
	f.authUser, f.authPass = user, pass
	f.mu.Unlock()
	if user == f.user && pass == f.pass {
		return reply("235 2.7.0 Authentication successful")
	}
	fail := f.authFail
	if fail == "" {
		fail = "535 5.7.8 Authentication failed"
	}
	return reply(fail)
}
