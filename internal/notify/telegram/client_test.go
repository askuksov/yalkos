package telegram_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/askuksov/yalkos/internal/notify/channel"
	"github.com/askuksov/yalkos/internal/notify/telegram"
)

const token = "123456:SECRET-token_value"

type call struct {
	Method string
	Body   map[string]any
}

// bot is a fake Bot API that answers every request with one status and body.
type bot struct {
	*httptest.Server
	mu     sync.Mutex
	status int
	reply  string
	calls  []call
}

func newBot(t *testing.T, status int, reply string) *bot {
	t.Helper()
	b := &bot{status: status, reply: reply}
	b.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := map[string]any{}
		_ = json.Unmarshal(raw, &body)
		method, ok := strings.CutPrefix(r.URL.Path, "/bot"+token+"/")
		if !ok {
			http.Error(w, "wrong token", http.StatusNotFound)
			return
		}
		b.mu.Lock()
		b.calls = append(b.calls, call{method, body})
		status, reply := b.status, b.reply
		b.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(b.Close)
	return b
}

func (b *bot) last(t *testing.T) call {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.calls) == 0 {
		t.Fatal("the bot got no request")
	}
	return b.calls[len(b.calls)-1]
}

func (b *bot) client() *telegram.Client {
	return telegram.New(token, telegram.Options{BaseURL: b.URL, AllowPrivate: true})
}

func TestGetMe(t *testing.T) {
	b := newBot(t, 200, `{"ok":true,"result":{"id":123456,"is_bot":true,"username":"yalkos_bot"}}`)
	name, err := b.client().GetMe(context.Background())
	if err != nil || name != "yalkos_bot" {
		t.Fatalf("name = %q, err %v", name, err)
	}
	if got := b.last(t).Method; got != "getMe" {
		t.Errorf("method = %q", got)
	}
}

func TestGetMeWithoutUsername(t *testing.T) {
	b := newBot(t, 200, `{"ok":true,"result":{"id":1}}`)
	if _, err := b.client().GetMe(context.Background()); err == nil {
		t.Fatal("a bot without a username is not usable for links")
	}
}

func TestGetUpdates(t *testing.T) {
	b := newBot(t, 200, `{"ok":true,"result":[
		{"update_id":10,"message":{"text":"/start abc","chat":{"id":42,"type":"private","username":"anna"},"from":{"username":"anna_from"}}},
		{"update_id":11,"message":{"text":"hi","chat":{"id":-7,"type":"group"},"from":{"username":"bob"}}},
		{"update_id":12,"edited_channel_post":{}},
		{"update_id":13,"message":{"chat":{"id":43,"type":"private"},"from":{"username":"carl"}}}
	]}`)
	got, err := b.client().GetUpdates(context.Background(), 10, 50*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	want := []telegram.Update{
		{ID: 10, ChatID: 42, ChatType: "private", Username: "anna", Text: "/start abc"},
		{ID: 11, ChatID: -7, ChatType: "group", Username: "bob", Text: "hi"},
		{ID: 12},
		{ID: 13, ChatID: 43, ChatType: "private", Username: "carl"},
	}
	if len(got) != len(want) {
		t.Fatalf("updates = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("update %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	c := b.last(t)
	if c.Method != "getUpdates" || c.Body["offset"] != float64(10) || c.Body["timeout"] != float64(50) {
		t.Errorf("call = %+v", c)
	}
}

func TestSendMessage(t *testing.T) {
	b := newBot(t, 200, `{"ok":true,"result":{"message_id":1}}`)
	if err := b.client().SendMessage(context.Background(), 42, "<b>hi</b>"); err != nil {
		t.Fatal(err)
	}
	c := b.last(t)
	if c.Method != "sendMessage" || c.Body["chat_id"] != float64(42) || c.Body["text"] != "<b>hi</b>" ||
		c.Body["parse_mode"] != "HTML" || c.Body["disable_web_page_preview"] != true {
		t.Errorf("call = %+v", c)
	}
}

func TestTelegramErrorHidesToken(t *testing.T) {
	ctx := context.Background()
	closed := newBot(t, 200, `{}`)
	closed.Close()
	// A description that repeats the token is dropped.
	leaky := newBot(t, 400, `{"ok":false,"error_code":400,"description":"Bad Request: bot `+token+` is wrong"}`)
	for name, c := range map[string]*telegram.Client{
		"500":          newBot(t, 500, `<html>`+token+`</html>`).client(),
		"500 json":     newBot(t, 500, `{"ok":false,"error_code":500,"description":"Internal Server Error"}`).client(),
		"leaky":        leaky.client(),
		"refused":      closed.client(),
		"bad scheme":   telegram.New(token, telegram.Options{BaseURL: "ftp://127.0.0.1", AllowPrivate: true}),
		"not an url":   telegram.New(token, telegram.Options{BaseURL: "://" + token, AllowPrivate: true}),
		"unauthorized": newBot(t, 401, `{"ok":false,"error_code":401,"description":"Unauthorized"}`).client(),
	} {
		t.Run(name, func(t *testing.T) {
			errs := map[string]error{"getMe": nil, "getUpdates": nil, "sendMessage": c.SendMessage(ctx, 1, "x")}
			_, errs["getMe"] = c.GetMe(ctx)
			_, errs["getUpdates"] = c.GetUpdates(ctx, 0, time.Second)
			for method, err := range errs {
				if err == nil {
					t.Fatalf("%s: no error", method)
				}
				for _, text := range []string{err.Error(), textOf(err)} {
					for _, secret := range []string{token, "SECRET", "123456:", "/bot", "127.0.0.1", "nonexistent"} {
						if strings.Contains(text, secret) {
							t.Errorf("%s: error %q shows %q", method, text, secret)
						}
					}
				}
			}
		})
	}
}

// textOf is what a sender shows of an error: the text of a *channel.Error.
func textOf(err error) string {
	var e *channel.Error
	if errors.As(err, &e) {
		return e.Text
	}
	return ""
}

func TestTelegramErrorWording(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name      string
		status    int
		reply     string
		text      string
		code      int
		permanent bool
	}{
		{"server error", 500, `<html>oops</html>`, "HTTP 500 Internal Server Error", 500, false},
		{"description", 400, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`, "HTTP 400 Bad Request: chat not found", 400, true},
		{"rate limit", 429, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 3"}`, "HTTP 429 Too Many Requests: retry after 3", 429, false},
		{"conflict", 409, `{"ok":false,"error_code":409,"description":"Conflict: terminated by other getUpdates request"}`, "HTTP 409 Conflict: terminated by other getUpdates request", 409, true},
		{"not ok with 200", 200, `{"ok":false,"error_code":400,"description":"Bad Request"}`, "HTTP 400 Bad Request", 400, true},
		{"redirect", 302, ``, "HTTP 302 Found", 302, false},
		{"control characters", 400, `{"ok":false,"error_code":400,"description":"a\u0000b"}`, "HTTP 400 Bad Request: ab", 400, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := newBot(t, tc.status, tc.reply).client().SendMessage(ctx, 1, "x")
			var ce *channel.Error
			if !errors.As(err, &ce) {
				t.Fatalf("err = %#v, want a *channel.Error", err)
			}
			if ce.Text != tc.text || ce.Status != tc.code || ce.Permanent != tc.permanent {
				t.Errorf("error = %+v, want %q %d permanent %v", ce, tc.text, tc.code, tc.permanent)
			}
			// The other calls report the same failure as a *telegram.Error.
			_, err = newBot(t, tc.status, tc.reply).client().GetMe(ctx)
			var te *telegram.Error
			if !errors.As(err, &te) || te.Code != tc.code {
				t.Errorf("GetMe err = %#v, want a *telegram.Error with code %d", err, tc.code)
			}
		})
	}
}

func TestTelegramDescriptionIsShortened(t *testing.T) {
	long := strings.Repeat("x", 1000)
	err := newBot(t, 400, `{"ok":false,"error_code":400,"description":"`+long+`"}`).client().SendMessage(context.Background(), 1, "x")
	if got := len([]rune(textOf(err))); got > 300 {
		t.Errorf("error text has %d characters", got)
	}
}

func TestTelegram403Permanent(t *testing.T) {
	b := newBot(t, 403, `{"ok":false,"error_code":403,"description":"Forbidden: bot was blocked by the user"}`)
	err := b.client().SendMessage(context.Background(), 42, "x")
	var ce *channel.Error
	if !errors.As(err, &ce) || ce.Status != 403 || !ce.Permanent {
		t.Fatalf("err = %#v, want a permanent 403", err)
	}
	if !strings.Contains(ce.Text, "bot was blocked by the user") {
		t.Errorf("text = %q", ce.Text)
	}
}

func TestTelegramCategories(t *testing.T) {
	ctx := context.Background()
	// A server that never answers: the call times out.
	hang := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hang }))
	t.Cleanup(func() { close(hang); slow.Close() })
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	err := telegram.New(token, telegram.Options{BaseURL: slow.URL, AllowPrivate: true}).SendMessage(short, 1, "x")
	if got := textOf(err); got != "timed out" {
		t.Errorf("slow server: text = %q", got)
	}

	ln, lerr := net.Listen("tcp", "127.0.0.1:0")
	if lerr != nil {
		t.Fatal(lerr)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	err = telegram.New(token, telegram.Options{BaseURL: "http://" + addr, AllowPrivate: true}).SendMessage(ctx, 1, "x")
	if got := textOf(err); got != "connection refused" {
		t.Errorf("closed port: text = %q", got)
	}
}

func TestTelegramCanceled(t *testing.T) {
	b := newBot(t, 200, `{"ok":true,"result":[]}`)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := b.client().GetUpdates(ctx, 0, time.Second)
	if err == nil || !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want one that is context.Canceled", err)
	}
}

func TestTelegramDoesNotFollowRedirects(t *testing.T) {
	var hits int
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	t.Cleanup(target.Close)
	redirect := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusFound))
	t.Cleanup(redirect.Close)
	err := telegram.New(token, telegram.Options{BaseURL: redirect.URL, AllowPrivate: true}).SendMessage(context.Background(), 1, "x")
	if hits != 0 || textOf(err) != "HTTP 302 Found" {
		t.Errorf("hits %d, err %v", hits, err)
	}
}
