package mail

import (
	"errors"
	"net/smtp"
	"strings"
)

// loginAuth is the LOGIN mechanism: the server prompts "Username:" and
// "Password:" and the client answers each. It is not in net/smtp but many
// providers (Office 365 among them) offer only LOGIN besides XOAUTH2.
type loginAuth struct {
	username, password string
	step               int // prompts answered so far
}

// Start refuses to send credentials over an unencrypted connection to a host
// other than the local one, as smtp.PlainAuth does.
func (a *loginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS && !isLocalhost(server.Name) {
		return "", nil, errors.New("unencrypted connection")
	}
	a.step = 0
	return "LOGIN", nil, nil
}

// Next answers the server's prompt, already decoded from base64 by net/smtp.
// A prompt starting with "username" or "password" (case ignored) gets that
// value; any other prompt is answered by its place: the first with the
// username, the second with the password.
func (a *loginAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.step++
	prompt := strings.ToLower(string(fromServer))
	switch {
	case strings.HasPrefix(prompt, "username"):
		return []byte(a.username), nil
	case strings.HasPrefix(prompt, "password"):
		return []byte(a.password), nil
	case a.step == 1:
		return []byte(a.username), nil
	case a.step == 2:
		return []byte(a.password), nil
	}
	return nil, errors.New("unexpected LOGIN prompt")
}

func isLocalhost(name string) bool {
	return name == "localhost" || name == "127.0.0.1" || name == "::1"
}
