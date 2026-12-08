package mail_test

import (
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"
	"time"

	ymail "github.com/askuksov/yalkos/internal/mail"
)

var fixedNow = time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

func TestMessageGolden(t *testing.T) {
	ymail.StubIDs(t, "b0b0b0b0", "0123456789abcdef")
	m := ymail.Message{
		To:      "x@y.z",
		Subject: "Hello",
		Text:    "Hi there.\n\nOpen https://t.example/a\n",
		HTML:    "<p>Hi there.</p>\n",
	}
	b, err := m.Bytes("Yalkos <yalkos@example.com>", fixedNow)
	if err != nil {
		t.Fatalf("Bytes: %v", err)
	}
	s := string(b)
	if strings.Contains(strings.ReplaceAll(s, "\r\n", ""), "\n") {
		t.Error("message has a bare LF line end")
	}
	checkGolden(t, "message.golden", lf(s))
}

func TestMessageRejectsHeaderInjection(t *testing.T) {
	ok := ymail.Message{To: "x@y.z", Subject: "Hi", Text: "t", HTML: "<p>t</p>"}
	cases := []struct {
		name string
		m    ymail.Message
		from string
	}{
		{"to", ymail.Message{To: "a@b.c\r\nBcc: x@y.z", Subject: ok.Subject, Text: ok.Text, HTML: ok.HTML}, "y@z.example"},
		{"subject", ymail.Message{To: ok.To, Subject: "Hi\nBcc: x", Text: ok.Text, HTML: ok.HTML}, "y@z.example"},
		{"from", ok, "Y <y@z>\r\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := c.m.Bytes(c.from, fixedNow)
			if !errors.Is(err, ymail.ErrHeader) {
				t.Fatalf("err = %v, want ErrHeader", err)
			}
		})
	}
}

func TestMessageRejectsBadAddress(t *testing.T) {
	m := ymail.Message{To: "not an address", Subject: "Hi", Text: "t", HTML: "<p>t</p>"}
	if _, err := m.Bytes("y@z.example", fixedNow); err == nil {
		t.Error("bad To accepted")
	}
	m.To = "x@y.z"
	if _, err := m.Bytes("nobody", fixedNow); err == nil {
		t.Error("bad From accepted")
	}
}

func TestMessageEncodesLongNonASCIISubject(t *testing.T) {
	m := ymail.Message{
		To:      "x@y.z",
		Subject: strings.Repeat("Сброс пароля для Яlkos, ", 6) + "конец",
		Text:    "t",
		HTML:    "<p>t</p>",
	}
	b, err := m.Bytes("y@z.example", fixedNow)
	if err != nil {
		t.Fatalf("Bytes: %v", err)
	}
	s := string(b)
	for _, line := range strings.Split(s, "\r\n") {
		if len(line) > 78 {
			t.Errorf("line longer than 78 bytes: %q", line)
		}
	}
	msg, err := mail.ReadMessage(strings.NewReader(s))
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil || subject != m.Subject {
		t.Errorf("Subject = %q (%v), want %q", subject, err, m.Subject)
	}
}

func TestMessageEncodesNonASCII(t *testing.T) {
	long := strings.Repeat("Ä long line ", 12)
	m := ymail.Message{
		To:      "x@y.z",
		Subject: "Привет, Jöns",
		Text:    "first\n.\n" + long + "\n",
		HTML:    "<p>Jöns</p>",
	}
	b, err := m.Bytes("Jöns <y@z.example>", fixedNow)
	if err != nil {
		t.Fatalf("Bytes: %v", err)
	}
	s := string(b)
	if !strings.Contains(s, "\r\nSubject: =?utf-8?q?") {
		t.Errorf("subject not Q-encoded:\n%s", s)
	}
	for _, line := range strings.Split(s, "\r\n") {
		if len(line) > 78 {
			t.Errorf("line longer than 78 bytes: %q", line)
		}
	}
	if !strings.Contains(s, "=\r\n") {
		t.Error("long body line not soft-wrapped")
	}

	msg, err := mail.ReadMessage(strings.NewReader(s))
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil || subject != m.Subject {
		t.Errorf("Subject = %q (%v), want %q", subject, err, m.Subject)
	}
	from, err := mail.ParseAddress(msg.Header.Get("From"))
	if err != nil || from.Name != "Jöns" || from.Address != "y@z.example" {
		t.Errorf("From = %+v (%v)", from, err)
	}
	if id := msg.Header.Get("Message-Id"); !strings.HasPrefix(id, "<") || !strings.HasSuffix(id, "@z.example>") {
		t.Errorf("Message-ID = %q", id)
	}
	if got := msg.Header.Get("Auto-Submitted"); got != "auto-generated" {
		t.Errorf("Auto-Submitted = %q", got)
	}

	parts := readParts(t, msg)
	if len(parts) != 2 {
		t.Fatalf("parts = %d, want 2", len(parts))
	}
	if parts["text/plain"] != "first\r\n.\r\n"+long+"\r\n" {
		t.Errorf("text part = %q", parts["text/plain"])
	}
	if parts["text/html"] != m.HTML {
		t.Errorf("html part = %q", parts["text/html"])
	}
}

// readParts decodes a multipart/alternative body into media type → content.
func readParts(t *testing.T, msg *mail.Message) map[string]string {
	t.Helper()
	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/alternative" {
		t.Fatalf("Content-Type = %q (%v)", msg.Header.Get("Content-Type"), err)
	}
	out := map[string]string{}
	r := multipart.NewReader(msg.Body, params["boundary"])
	for {
		p, err := r.NextRawPart()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatalf("NextRawPart: %v", err)
		}
		ct, cparams, err := mime.ParseMediaType(p.Header.Get("Content-Type"))
		if err != nil || cparams["charset"] != "utf-8" {
			t.Fatalf("part Content-Type = %q (%v)", p.Header.Get("Content-Type"), err)
		}
		if cte := p.Header.Get("Content-Transfer-Encoding"); cte != "quoted-printable" {
			t.Fatalf("part encoding = %q", cte)
		}
		body, err := io.ReadAll(quotedprintable.NewReader(p))
		if err != nil {
			t.Fatalf("decode part: %v", err)
		}
		out[ct] = string(body)
	}
}
