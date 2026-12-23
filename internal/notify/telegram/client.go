// Package telegram is a small client of the Telegram Bot API: the calls the
// instance's bot needs, on the standard library. The bot token is part of the
// request address, so nothing here puts an address, or the text of an error
// that holds one, into an error, a log line or a result.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/askuksov/yalkos/internal/buildinfo"
	"github.com/askuksov/yalkos/internal/domain/webhook"
	"github.com/askuksov/yalkos/internal/netguard"
	"github.com/askuksov/yalkos/internal/notify/channel"
)

const (
	// DefaultBaseURL is the address of the Bot API.
	DefaultBaseURL = "https://api.telegram.org"
	// callTimeout bounds every call but getUpdates.
	callTimeout = channel.Timeout
	// pollSlack is how long a long poll may take beyond the time Telegram is
	// asked to wait.
	pollSlack = 10 * time.Second
	// maxReply bounds what is read of an answer.
	maxReply = 4 << 20
	// maxText is the longest error text.
	maxText = 300
)

// Options configure a Client. BaseURL defaults to the Bot API; HTTP, when
// set, replaces the client that makes the calls. AllowPrivate lets the
// default client dial private and loopback addresses, for a Bot API server of
// one's own and for tests.
type Options struct {
	BaseURL      string
	HTTP         *http.Client
	AllowPrivate bool
}

// Client calls the Bot API as one bot.
type Client struct {
	token string
	base  string
	http  *http.Client
}

// New builds a Client for a bot token.
func New(token string, o Options) *Client {
	if o.BaseURL == "" {
		o.BaseURL = DefaultBaseURL
	}
	if o.HTTP == nil {
		// The Bot API is on the public internet: private addresses are not
		// dialed unless allowed. No proxy: it would see the token. No redirects.
		d := &net.Dialer{Timeout: channel.Timeout, Control: netguard.Control(o.AllowPrivate)}
		o.HTTP = &http.Client{
			Transport:     &http.Transport{DialContext: d.DialContext, DisableCompression: true, TLSHandshakeTimeout: channel.Timeout, IdleConnTimeout: time.Minute},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	return &Client{token: token, base: strings.TrimRight(o.BaseURL, "/"), http: o.HTTP}
}

// Error is a failed call. Code is the HTTP status, or the code in the answer;
// zero when the exchange itself failed, and then Description tells how, in a
// fixed word ("timed out", "connection failed"). It is built without the
// request address, which holds the bot token.
type Error struct {
	Code        int
	Description string
	// cause is the context error behind a call that was stopped, for errors.Is.
	cause error
}

// Error is the text: the status, and what Telegram said when that is safe.
func (e *Error) Error() string {
	if e.Code == 0 {
		return e.Description
	}
	text := "HTTP " + strconv.Itoa(e.Code)
	status := http.StatusText(e.Code)
	switch {
	case e.Description == "":
		return strings.TrimSpace(text + " " + status)
	case status != "" && strings.HasPrefix(e.Description, status):
		// Telegram's own wording already starts with the status.
		return text + " " + e.Description
	case status != "":
		return text + " " + status + ": " + e.Description
	}
	return text + ": " + e.Description
}

// Unwrap gives the context error of a call that was canceled or ran out of time.
func (e *Error) Unwrap() error { return e.cause }

// Update is a message to the bot. Updates of other kinds, and messages without
// text, come with the fields they lack left empty; ID is always set, so that
// the offset can move past them.
type Update struct {
	ID       int64
	ChatID   int64
	ChatType string
	Username string
	Text     string
}

// GetMe returns the username of the bot.
func (c *Client) GetMe(ctx context.Context) (string, error) {
	var me struct {
		Username string `json:"username"`
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	if err := c.call(ctx, "getMe", struct{}{}, &me); err != nil {
		return "", err
	}
	if me.Username == "" {
		return "", &Error{Description: "the bot has no username"}
	}
	return me.Username, nil
}

// GetUpdates waits up to timeout for messages from offset on and returns them.
func (c *Client) GetUpdates(ctx context.Context, offset int64, timeout time.Duration) ([]Update, error) {
	var raw []struct {
		ID      int64 `json:"update_id"`
		Message *struct {
			Text string `json:"text"`
			Chat struct {
				ID       int64  `json:"id"`
				Type     string `json:"type"`
				Username string `json:"username"`
			} `json:"chat"`
			From struct {
				Username string `json:"username"`
			} `json:"from"`
		} `json:"message"`
	}
	ctx, cancel := context.WithTimeout(ctx, timeout+pollSlack)
	defer cancel()
	req := map[string]any{"offset": offset, "timeout": int(timeout / time.Second), "allowed_updates": []string{"message"}}
	if err := c.call(ctx, "getUpdates", req, &raw); err != nil {
		return nil, err
	}
	out := make([]Update, len(raw))
	for i, r := range raw {
		out[i] = Update{ID: r.ID}
		if m := r.Message; m != nil {
			out[i].ChatID, out[i].ChatType, out[i].Text = m.Chat.ID, m.Chat.Type, m.Text
			if out[i].Username = m.Chat.Username; out[i].Username == "" {
				out[i].Username = m.From.Username
			}
		}
	}
	return out, nil
}

// SendMessage sends html (Telegram's HTML subset) to a chat, without link
// previews. An error is a *channel.Error, so a sender can show it: it holds
// no address, and a 4xx other than 408 and 429 is permanent.
func (c *Client) SendMessage(ctx context.Context, chatID int64, html string) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	err := c.call(ctx, "sendMessage", map[string]any{
		"chat_id": chatID, "text": html, "parse_mode": "HTML", "disable_web_page_preview": true,
	}, nil)
	if err == nil {
		return nil
	}
	var e *Error
	if !errors.As(err, &e) {
		return &channel.Error{Text: "sending to Telegram failed"}
	}
	return &channel.Error{
		Status: e.Code, Text: webhook.CleanText(e.Error(), maxText),
		Permanent: e.Code >= 400 && e.Code < 500 && e.Code != http.StatusRequestTimeout && e.Code != http.StatusTooManyRequests,
	}
}

// envelope is the answer of every call.
type envelope struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
}

// call posts a method and decodes its result into out (nil to ignore it).
func (c *Client) call(ctx context.Context, method string, params, out any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return &Error{Description: "the request is not valid"}
	}
	// The address holds the token: an error that quotes it is never passed on.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/bot"+c.token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return &Error{Description: "the address is not valid"}
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "Yalkos/"+buildinfo.Version)
	resp, err := c.http.Do(req)
	if err != nil {
		e := &Error{Description: channel.FailureText(err)}
		switch {
		case errors.Is(err, context.Canceled):
			e.cause = context.Canceled
		case errors.Is(err, context.DeadlineExceeded):
			e.cause = context.DeadlineExceeded
		}
		return e
	}
	defer func() { _ = resp.Body.Close() }()
	var env envelope
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxReply))
	_ = json.Unmarshal(raw, &env) // a body that is not JSON leaves env empty

	if resp.StatusCode >= 200 && resp.StatusCode <= 299 && env.OK {
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(env.Result, out); err != nil {
			return &Error{Description: "the answer is not valid"}
		}
		return nil
	}
	e := &Error{Code: resp.StatusCode}
	if e.Code >= 200 && e.Code <= 299 {
		e.Code = env.ErrorCode
		if e.Code == 0 {
			return &Error{Description: "the answer is not valid"}
		}
	}
	e.Description = c.safeDescription(env.Description)
	return e
}

// safeDescription is what Telegram said about a failure, when it may be shown:
// cleaned, short, and free of the token.
func (c *Client) safeDescription(s string) string {
	secret := c.token
	if _, after, ok := strings.Cut(c.token, ":"); ok {
		secret = after
	}
	if s == "" || strings.Contains(s, c.token) || (secret != "" && strings.Contains(s, secret)) {
		return ""
	}
	return strings.TrimSpace(webhook.CleanText(s, maxText))
}
