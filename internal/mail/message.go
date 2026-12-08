// Package mail builds outgoing emails: RFC 5322 messages with a plain-text
// and an HTML alternative, rendered from embedded, translatable templates.
package mail

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strings"
	"time"
)

// ErrHeader is returned when a header value would contain a line break,
// which could inject further headers into the message.
var ErrHeader = errors.New("mail: header contains a line break")

// Message is one email before it is sent. From and Date are added by the
// sender at send time.
type Message struct {
	To      string
	Subject string
	Text    string
	HTML    string
}

// newBoundary and newMessageID return random tokens; tests replace them to
// get stable output.
var (
	newBoundary  = randomHex
	newMessageID = randomHex
)

func randomHex() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // never fails: crypto/rand aborts the program instead
	return hex.EncodeToString(b)
}

// Bytes renders the message as RFC 5322 text with CRLF line ends: headers
// From, To, Subject (RFC 2047 encoded when not plain ASCII), Date in UTC,
// Message-ID on the domain of from, MIME-Version and Auto-Submitted, then a
// multipart/alternative body with text/plain and text/html parts, both UTF-8
// and quoted-printable.
func (m Message) Bytes(from string, now time.Time) ([]byte, error) {
	for _, v := range []string{from, m.To, m.Subject} {
		if strings.ContainsAny(v, "\r\n") {
			return nil, ErrHeader
		}
	}
	fromAddr, err := mail.ParseAddress(from)
	if err != nil {
		return nil, fmt.Errorf("mail: from address: %w", err)
	}
	toAddr, err := mail.ParseAddress(m.To)
	if err != nil {
		return nil, fmt.Errorf("mail: to address: %w", err)
	}
	domain := fromAddr.Address[strings.LastIndexByte(fromAddr.Address, '@')+1:]

	var buf bytes.Buffer
	body := multipart.NewWriter(&buf)
	if err := body.SetBoundary(newBoundary()); err != nil {
		return nil, fmt.Errorf("mail: boundary: %w", err)
	}

	header := func(name, value string) {
		buf.WriteString(name + ":")
		if !strings.HasPrefix(value, "\r\n") {
			buf.WriteString(" ")
		}
		buf.WriteString(value + "\r\n")
	}
	header("From", formatAddress(fromAddr))
	header("To", formatAddress(toAddr))
	header("Subject", encodeHeader("Subject", m.Subject))
	header("Date", now.UTC().Format(time.RFC1123Z))
	header("Message-ID", "<"+newMessageID()+"@"+domain+">")
	header("MIME-Version", "1.0")
	header("Auto-Submitted", "auto-generated")
	header("Content-Type", mime.FormatMediaType("multipart/alternative",
		map[string]string{"boundary": body.Boundary()}))
	buf.WriteString("\r\n")

	if err := writePart(body, "text/plain", m.Text); err != nil {
		return nil, err
	}
	if err := writePart(body, "text/html", m.HTML); err != nil {
		return nil, err
	}
	if err := body.Close(); err != nil {
		return nil, fmt.Errorf("mail: close body: %w", err)
	}
	return buf.Bytes(), nil
}

// formatAddress writes a bare address when there is no display name and
// otherwise lets net/mail quote or encode the name.
func formatAddress(a *mail.Address) string {
	if a.Name == "" {
		return a.Address
	}
	return a.String()
}

// maxLine is the line length RFC 5322 recommends, CRLF excluded.
const maxLine = 78

// encodeHeader returns the value s of header name unchanged when it is
// printable ASCII, otherwise as RFC 2047 "Q" encoded words (at most 75 bytes
// each) on separate folded lines. When the first word does not fit after
// "name: ", the value starts on a folded line of its own, so no line is
// longer than maxLine.
func encodeHeader(name, s string) string {
	plain := true
	for _, r := range s {
		if (r < 0x20 && r != '\t') || r > 0x7e {
			plain = false
			break
		}
	}
	if plain {
		return s
	}
	// Encoded words never contain spaces, so every space separates two words.
	words := strings.Split(mime.QEncoding.Encode("utf-8", s), " ")
	value := strings.Join(words, "\r\n ")
	if len(name)+len(": ")+len(words[0]) > maxLine {
		value = "\r\n " + value
	}
	return value
}

func writePart(w *multipart.Writer, mediaType, content string) error {
	h := textproto.MIMEHeader{}
	h.Set("Content-Type", mediaType+"; charset=utf-8")
	h.Set("Content-Transfer-Encoding", "quoted-printable")
	part, err := w.CreatePart(h)
	if err != nil {
		return fmt.Errorf("mail: %s part: %w", mediaType, err)
	}
	qp := quotedprintable.NewWriter(part)
	if _, err := qp.Write([]byte(content)); err != nil {
		return fmt.Errorf("mail: %s part: %w", mediaType, err)
	}
	if err := qp.Close(); err != nil {
		return fmt.Errorf("mail: %s part: %w", mediaType, err)
	}
	return nil
}
