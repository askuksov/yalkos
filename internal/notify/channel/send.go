package channel

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/askuksov/yalkos/internal/buildinfo"
	"github.com/askuksov/yalkos/internal/domain/webhook"
	"github.com/askuksov/yalkos/internal/netguard"
	"github.com/askuksov/yalkos/internal/notify"
	"github.com/askuksov/yalkos/internal/webhook/delivery"
)

const (
	// Timeout bounds one send, connecting and answering together.
	Timeout = 10 * time.Second
	// maxErrorChars is the longest error text.
	maxErrorChars = 300
	// SignatureHeader carries the signature of a generic webhook body.
	SignatureHeader = "Yalkos-Signature"
	// maxHeader bounds a header text, such as the ntfy title.
	maxHeader = 250
)

// Options configure a Sender. UserAgent defaults to Yalkos/<version>; Now
// stamps webhook bodies (time.Now when nil). Telegram may be nil: sending to
// a Telegram channel then fails.
type Options struct {
	AllowPrivate bool
	UserAgent    string
	Telegram     Telegram
	Now          func() time.Time
}

// Sender sends digests to channels. It never follows redirects, and refuses
// private and special addresses unless AllowPrivate.
type Sender struct {
	allowPrivate bool
	userAgent    string
	telegram     Telegram
	now          func() time.Time
	client       *http.Client
}

// NewSender builds a Sender.
func NewSender(o Options) *Sender {
	if o.UserAgent == "" {
		o.UserAgent = "Yalkos/" + buildinfo.Version
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	// The address is checked where the connection is made, so a host name
	// that resolves to a forbidden address cannot get around the check. No
	// proxy: it would hide the address dialed.
	d := &net.Dialer{Timeout: Timeout, Control: netguard.Control(o.AllowPrivate)}
	return &Sender{
		allowPrivate: o.AllowPrivate, userAgent: o.UserAgent, telegram: o.Telegram, now: o.Now,
		client: &http.Client{
			Timeout: Timeout,
			// No idle connections are kept to addresses people chose.
			Transport:     &http.Transport{DialContext: d.DialContext, DisableCompression: true, DisableKeepAlives: true, TLSHandshakeTimeout: Timeout},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// Send sends the digest to a channel. Every failure is an *Error.
func (s *Sender) Send(ctx context.Context, k Kind, c Config, d notify.Digest) error {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	if k == KindTelegram {
		return s.sendTelegram(ctx, c, d)
	}
	if err := Validate(k, c, s.allowPrivate); err != nil {
		return &Error{Text: webhook.CleanText("channel settings are not valid: "+err.Error(), maxErrorChars), Permanent: true}
	}
	var req *request
	switch k {
	case KindDiscord:
		req = jsonRequest(c.URL, map[string]any{
			"content": discordMarkup.render(d),
			// Titles and comments are other people's text: no pings.
			"allowed_mentions": map[string]any{"parse": []string{}},
		})
	case KindSlack:
		req = jsonRequest(c.URL, map[string]string{"text": slackMarkup.render(d)})
	case KindNtfy:
		req = ntfyRequest(c, d)
	case KindWebhook:
		if c.Secret == "" {
			return &Error{Text: "the webhook has no signing secret", Permanent: true}
		}
		req = webhookRequest(c, d, s.now())
	}
	return s.do(ctx, req)
}

// request is a POST to build.
type request struct {
	url     string
	body    []byte
	headers map[string]string
}

func jsonRequest(target string, payload any) *request {
	body, _ := json.Marshal(payload) // only strings and slices of them
	return &request{url: target, body: body, headers: map[string]string{"Content-Type": "application/json; charset=utf-8"}}
}

func ntfyRequest(c Config, d notify.Digest) *request {
	click := d.InboxURL
	if len(d.Issues) == 1 && d.More == 0 && d.Issues[0].URL != "" {
		click = d.Issues[0].URL
	}
	r := &request{
		url:  strings.TrimRight(ntfyServer(c), "/") + "/" + c.Topic,
		body: []byte(ntfyMarkup.render(d)),
		headers: map[string]string{
			"Content-Type": "text/plain; charset=utf-8",
			"Title":        headerText(notify.Subject(d)),
		},
	}
	if click != "" {
		r.headers["Click"] = click
	}
	if c.Token != "" {
		r.headers["Authorization"] = "Bearer " + c.Token
	}
	return r
}

// headerText makes a text fit a header: one line, short, and encoded when it
// is not ASCII.
func headerText(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, singleLine(s))
	if r := []rune(s); len(r) > maxHeader {
		s = string(r[:maxHeader-1]) + "…"
	}
	return mime.QEncoding.Encode("utf-8", s)
}

type webhookEvent struct {
	Kind  string            `json:"kind"`
	Actor string            `json:"actor,omitempty"`
	Via   string            `json:"via,omitempty"`
	At    *time.Time        `json:"at,omitempty"`
	Data  map[string]string `json:"data"`
}

type webhookIssue struct {
	Identifier string         `json:"identifier"`
	Title      string         `json:"title"`
	URL        string         `json:"url"`
	Events     []webhookEvent `json:"events"`
}

type webhookRecipient struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name"`
}

type webhookBody struct {
	Type      string           `json:"type"`
	Recipient webhookRecipient `json:"recipient"`
	Issues    []webhookIssue   `json:"issues"`
	More      int              `json:"more"`
	SentAt    time.Time        `json:"sentAt"`
}

func webhookRequest(c Config, d notify.Digest, now time.Time) *request {
	d = capIssues(d)
	b := webhookBody{
		Type: "notifications", Recipient: webhookRecipient(d.Recipient),
		Issues: make([]webhookIssue, 0, len(d.Issues)), More: d.More, SentAt: now.UTC(),
	}
	for _, is := range d.Issues {
		out := webhookIssue{Identifier: is.Identifier, Title: is.Title, URL: is.URL, Events: make([]webhookEvent, 0, len(is.Events))}
		for _, e := range is.Events {
			ev := webhookEvent{Kind: e.Kind, Actor: e.Actor, Via: e.Via, Data: map[string]string{}}
			if !e.At.IsZero() {
				at := e.At.UTC()
				ev.At = &at
			}
			for k, v := range map[string]string{"from": e.From, "to": e.To, "excerpt": e.Excerpt, "due": e.DueDate} {
				if v != "" {
					ev.Data[k] = v
				}
			}
			out.Events = append(out.Events, ev)
		}
		b.Issues = append(b.Issues, out)
	}
	r := jsonRequest(c.URL, b)
	r.headers[SignatureHeader] = delivery.Sign(c.Secret, r.body)
	return r
}

func (s *Sender) sendTelegram(ctx context.Context, c Config, d notify.Digest) error {
	if s.telegram == nil {
		// Not permanent: the bot may be off only until the server starts
		// again, after a failed check of its token.
		return &Error{Text: "Telegram is not set up on this server"}
	}
	if c.ChatID == 0 {
		return &Error{Text: "the Telegram chat is not set", Permanent: true}
	}
	err := s.telegram.SendMessage(ctx, c.ChatID, telegramMarkup.render(d))
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return &Error{Status: e.Status, Text: webhook.CleanText(e.Text, maxErrorChars), Permanent: e.Permanent}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &Error{Text: "timeout after " + Timeout.String()}
	}
	// The error of an HTTP call to Telegram holds the bot token in its URL.
	return &Error{Text: "sending to Telegram failed"}
}

// do posts a request and words the outcome. The words are fixed categories:
// what a receiver or the network says is never repeated, because it may hold
// the address or a token.
func (s *Sender) do(ctx context.Context, r *request) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.url, bytes.NewReader(r.body))
	if err != nil {
		return &Error{Text: "the address is not valid", Permanent: true}
	}
	for k, v := range r.headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("User-Agent", s.userAgent)
	resp, err := s.client.Do(req)
	if err != nil {
		return &Error{Text: failure(err)}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
		return nil
	}
	return &Error{
		Status: resp.StatusCode, Text: statusText(resp.StatusCode),
		Permanent: resp.StatusCode >= 400 && resp.StatusCode < 500 &&
			resp.StatusCode != http.StatusRequestTimeout && resp.StatusCode != http.StatusTooManyRequests,
	}
}

// statusText is "HTTP 404 Not Found".
func statusText(code int) string {
	return strings.TrimSpace("HTTP " + strconv.Itoa(code) + " " + http.StatusText(code))
}

// FailureText names the kind of an error of an HTTP exchange, such as "timed
// out" or "connection refused". The error's own text, which may hold an
// address or a token, is never used.
func FailureText(err error) string { return failure(err) }

// failure names the kind of an error of the exchange; its own text is never
// used.
func failure(err error) string {
	var (
		ne      net.Error
		dns     *net.DNSError
		verify  *tls.CertificateVerificationError
		host    x509.HostnameError
		unknown x509.UnknownAuthorityError
		invalid x509.CertificateInvalidError
		record  tls.RecordHeaderError
	)
	switch {
	case errors.Is(err, netguard.ErrBlocked):
		return "address not allowed"
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		return "timed out"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.As(err, &dns):
		return "host not found"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.As(err, &verify), errors.As(err, &host), errors.As(err, &unknown), errors.As(err, &invalid),
		errors.As(err, &record), strings.Contains(err.Error(), "tls: "):
		return "TLS error"
	}
	return "connection failed"
}
