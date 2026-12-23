package channel_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/askuksov/yalkos/internal/notify"
	"github.com/askuksov/yalkos/internal/notify/channel"
	"github.com/askuksov/yalkos/internal/notify/telegram"
	"github.com/askuksov/yalkos/internal/webhook/delivery"
)

type got struct {
	Method, Path, Query string
	Header              http.Header
	Body                []byte
}

// receiver is a test server that records its requests and answers status.
type receiver struct {
	*httptest.Server
	mu     sync.Mutex
	status int
	reply  string
	reqs   []got
}

func newReceiver(t *testing.T) *receiver {
	t.Helper()
	r := &receiver{status: http.StatusNoContent}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.reqs = append(r.reqs, got{req.Method, req.URL.Path, req.URL.RawQuery, req.Header.Clone(), body})
		status, reply := r.status, r.reply
		r.mu.Unlock()
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) answer(status int, reply string) {
	r.mu.Lock()
	r.status, r.reply = status, reply
	r.mu.Unlock()
}

func (r *receiver) only(t *testing.T) got {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.reqs) != 1 {
		t.Fatalf("%d requests, want 1", len(r.reqs))
	}
	return r.reqs[0]
}

func (r *receiver) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.reqs)
}

func private() *channel.Sender { return channel.NewSender(channel.Options{AllowPrivate: true}) }

var at = time.Date(2026, 12, 23, 10, 30, 0, 0, time.UTC)

func oneIssue() notify.Digest {
	return notify.Digest{
		Recipient: notify.Recipient{ID: "u1", Email: "anna@example.com", Name: "Anna"},
		Issues: []notify.IssueDigest{{
			Identifier: "YLK-14", Title: "Notify *people* [now]", URL: "https://app.example.com/issue/YLK-14",
			Events: []notify.Event{
				{Kind: "assigned", Actor: "Anna", Via: "web", At: at},
				{Kind: "state", Actor: "Bob", Via: "mcp", From: "Todo", To: "In Progress", At: at},
				{Kind: "comment", Actor: "Bob", Excerpt: "see @everyone", At: at},
			},
		}},
		InboxURL: "https://app.example.com/inbox",
	}
}

func many(n int) notify.Digest {
	d := notify.Digest{InboxURL: "https://app.example.com/inbox"}
	for i := 1; i <= n; i++ {
		id := "YLK-" + string(rune('A'+i%26)) + strings.Repeat("x", i%3)
		d.Issues = append(d.Issues, notify.IssueDigest{
			Identifier: id, Title: "Issue " + id, URL: "https://app.example.com/issue/" + id,
			Events: []notify.Event{{Kind: "assigned", Actor: "Anna"}},
		})
	}
	return d
}

func TestSendDiscord(t *testing.T) {
	r := newReceiver(t)
	err := private().Send(context.Background(), channel.KindDiscord, channel.Config{URL: r.URL + "/api/webhooks/1/tok"}, oneIssue())
	if err != nil {
		t.Fatal(err)
	}
	g := r.only(t)
	if g.Method != "POST" || g.Path != "/api/webhooks/1/tok" || !strings.HasPrefix(g.Header.Get("Content-Type"), "application/json") {
		t.Errorf("request = %s %s %v", g.Method, g.Path, g.Header)
	}
	if ua := g.Header.Get("User-Agent"); !strings.HasPrefix(ua, "Yalkos/") {
		t.Errorf("User-Agent = %q", ua)
	}
	var body struct {
		Content         string `json:"content"`
		AllowedMentions struct {
			Parse []string `json:"parse"`
		} `json:"allowed_mentions"`
	}
	if err := json.Unmarshal(g.Body, &body); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`**[YLK-14](https://app.example.com/issue/YLK-14)** Notify \*people\* \[now\]`,
		"• Anna assigned you",
		"• Bob via MCP changed state Todo → In Progress",
		`• Bob commented: "see @everyone"`,
	} {
		if !strings.Contains(body.Content, want) {
			t.Errorf("content lacks %q:\n%s", want, body.Content)
		}
	}
	if len(body.Content) > 2000 {
		t.Errorf("content is %d long", len(body.Content))
	}
	if body.AllowedMentions.Parse == nil || len(body.AllowedMentions.Parse) != 0 {
		t.Errorf("allowed_mentions.parse = %v, want an empty list (no pings)", body.AllowedMentions.Parse)
	}
}

func TestSendSlack(t *testing.T) {
	r := newReceiver(t)
	d := oneIssue()
	d.Issues[0].Title = "Fix <b> & more"
	if err := private().Send(context.Background(), channel.KindSlack, channel.Config{URL: r.URL + "/services/T/B/X"}, d); err != nil {
		t.Fatal(err)
	}
	g := r.only(t)
	var body struct{ Text string }
	if err := json.Unmarshal(g.Body, &body); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"*<https://app.example.com/issue/YLK-14|YLK-14>* Fix &lt;b&gt; &amp; more",
		"• Anna assigned you",
		"• Bob via MCP changed state Todo → In Progress",
	} {
		if !strings.Contains(body.Text, want) {
			t.Errorf("text lacks %q:\n%s", want, body.Text)
		}
	}
}

func TestSendNtfy(t *testing.T) {
	r := newReceiver(t)
	c := channel.Config{Server: r.URL + "/", Topic: "alerts", Token: "tk_secret"}
	if err := private().Send(context.Background(), channel.KindNtfy, c, oneIssue()); err != nil {
		t.Fatal(err)
	}
	g := r.only(t)
	if g.Path != "/alerts" {
		t.Errorf("path = %q, want /alerts", g.Path)
	}
	if h := g.Header.Get("Title"); h != "3 updates in YLK-14" {
		t.Errorf("Title = %q", h)
	}
	if h := g.Header.Get("Click"); h != "https://app.example.com/issue/YLK-14" {
		t.Errorf("Click = %q, want the issue", h)
	}
	if h := g.Header.Get("Authorization"); h != "Bearer tk_secret" {
		t.Errorf("Authorization = %q", h)
	}
	body := string(g.Body)
	for _, want := range []string{"YLK-14 Notify *people* [now]", "• Bob via MCP changed state Todo → In Progress", "https://app.example.com/issue/YLK-14"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
}

func TestSendNtfyClickAndTitle(t *testing.T) {
	r := newReceiver(t)
	if err := private().Send(context.Background(), channel.KindNtfy, channel.Config{Server: r.URL, Topic: "t"}, many(3)); err != nil {
		t.Fatal(err)
	}
	g := r.only(t)
	if h := g.Header.Get("Click"); h != "https://app.example.com/inbox" {
		t.Errorf("Click = %q, want the inbox for several issues", h)
	}
	if h := g.Header.Get("Authorization"); h != "" {
		t.Errorf("Authorization = %q without a token", h)
	}

	r2 := newReceiver(t)
	d := oneIssue()
	d.Issues[0].Events = d.Issues[0].Events[:1]
	d.Issues[0].Title = "Привет\nмир"
	if err := private().Send(context.Background(), channel.KindNtfy, channel.Config{Server: r2.URL, Topic: "t"}, d); err != nil {
		t.Fatal(err)
	}
	title := r2.only(t).Header.Get("Title")
	if title != "YLK-14: Anna assigned you" || strings.ContainsAny(title, "\r\n") {
		t.Errorf("Title = %q", title)
	}
}

func TestSendNtfyBodyWithinBytes(t *testing.T) {
	r := newReceiver(t)
	d := oneIssue()
	for i := 0; i < 80; i++ {
		d.Issues[0].Events = append(d.Issues[0].Events, notify.Event{Kind: "comment", Actor: "Борис", Excerpt: strings.Repeat("слово ", 30)})
	}
	if err := private().Send(context.Background(), channel.KindNtfy, channel.Config{Server: r.URL, Topic: "t"}, d); err != nil {
		t.Fatal(err)
	}
	body := r.only(t).Body
	if len(body) > 4096 || !utf8.Valid(body) {
		t.Errorf("body is %d bytes, valid utf8 %v", len(body), utf8.Valid(body))
	}
	if !strings.HasSuffix(string(body), "…and more in your inbox https://app.example.com/inbox") {
		t.Errorf("body does not end by pointing to the inbox:\n...%s", body[len(body)-120:])
	}
}

func TestSendWebhookSigned(t *testing.T) {
	r := newReceiver(t)
	s := channel.NewSender(channel.Options{AllowPrivate: true, Now: func() time.Time { return at.Add(time.Minute) }})
	c := channel.Config{URL: r.URL + "/in", Secret: "whsec"}
	if err := s.Send(context.Background(), channel.KindWebhook, c, oneIssue()); err != nil {
		t.Fatal(err)
	}
	g := r.only(t)
	if want := delivery.Sign("whsec", g.Body); g.Header.Get("Yalkos-Signature") != want {
		t.Errorf("Yalkos-Signature = %q, want %q", g.Header.Get("Yalkos-Signature"), want)
	}
	if delivery.Sign("other", g.Body) == g.Header.Get("Yalkos-Signature") {
		t.Error("signature verifies with another secret")
	}
	var b struct {
		Type      string `json:"type"`
		Recipient struct{ ID, Email, Name string }
		Issues    []struct {
			Identifier, Title, URL string
			Events                 []struct {
				Kind, Actor, Via string
				At               time.Time
				Data             map[string]string
			}
		}
		More   int
		SentAt time.Time `json:"sentAt"`
	}
	if err := json.Unmarshal(g.Body, &b); err != nil {
		t.Fatal(err)
	}
	if b.Type != "notifications" || b.Recipient.Email != "anna@example.com" || b.Recipient.ID != "u1" || b.More != 0 || !b.SentAt.Equal(at.Add(time.Minute)) {
		t.Errorf("body = %+v", b)
	}
	if len(b.Issues) != 1 || b.Issues[0].Identifier != "YLK-14" || len(b.Issues[0].Events) != 3 {
		t.Fatalf("issues = %+v", b.Issues)
	}
	e := b.Issues[0].Events[1]
	if e.Kind != "state" || e.Actor != "Bob" || e.Via != "mcp" || !e.At.Equal(at) || e.Data["from"] != "Todo" || e.Data["to"] != "In Progress" {
		t.Errorf("event = %+v", e)
	}
	if b.Issues[0].Events[2].Data["excerpt"] != "see @everyone" {
		t.Errorf("comment data = %v", b.Issues[0].Events[2].Data)
	}
}

func TestSendWebhookNeedsSecret(t *testing.T) {
	r := newReceiver(t)
	err := private().Send(context.Background(), channel.KindWebhook, channel.Config{URL: r.URL}, oneIssue())
	var e *channel.Error
	if !errors.As(err, &e) || !e.Permanent || r.count() != 0 {
		t.Errorf("err = %v, requests = %d, want a permanent error and no request", err, r.count())
	}
}

func TestSendCutsLongDigest(t *testing.T) {
	r := newReceiver(t)
	if err := private().Send(context.Background(), channel.KindDiscord, channel.Config{URL: r.URL}, many(30)); err != nil {
		t.Fatal(err)
	}
	var body struct{ Content string }
	if err := json.Unmarshal(r.only(t).Body, &body); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(body.Content, "• Anna assigned you"); n != 20 {
		t.Errorf("%d issues listed, want 20", n)
	}
	if !strings.HasSuffix(body.Content, "[…and 10 more in your inbox](https://app.example.com/inbox)") {
		t.Errorf("content does not end with the count:\n%s", body.Content)
	}
	if utf8.RuneCountInString(body.Content) > 2000 {
		t.Errorf("content is %d characters", utf8.RuneCountInString(body.Content))
	}
}

func TestSendCutsLinesToTheLimit(t *testing.T) {
	d := oneIssue()
	for i := 0; i < 600; i++ {
		d.Issues[0].Events = append(d.Issues[0].Events, notify.Event{Kind: "comment", Actor: "Bob", Excerpt: strings.Repeat("x", 100)})
	}
	for _, c := range []struct {
		kind  channel.Kind
		limit int
		field string
	}{{channel.KindDiscord, 2000, "content"}, {channel.KindSlack, 40000, "text"}} {
		t.Run(string(c.kind), func(t *testing.T) {
			r := newReceiver(t)
			if err := private().Send(context.Background(), c.kind, channel.Config{URL: r.URL}, d); err != nil {
				t.Fatal(err)
			}
			var body map[string]any
			if err := json.Unmarshal(r.only(t).Body, &body); err != nil {
				t.Fatal(err)
			}
			text := body[c.field].(string)
			if utf8.RuneCountInString(text) > c.limit {
				t.Errorf("%d characters, limit %d", utf8.RuneCountInString(text), c.limit)
			}
			if !strings.Contains(text, "…and more in your inbox") {
				t.Errorf("no cut notice at the end:\n...%s", text[len(text)-100:])
			}
			// Only whole lines: the last line before the notice is a whole event.
			lines := strings.Split(text, "\n")
			if last := lines[len(lines)-3]; !strings.HasSuffix(last, strings.Repeat("x", 100)+`"`) {
				t.Errorf("a line was cut in the middle: %q", last)
			}
		})
	}
}

// A digest with thousands of events on one issue is cut in one pass: the
// message keeps whole lines within the limit, and cutting it does not build
// every shorter prefix.
func TestSendCutsManyEventsInOnePass(t *testing.T) {
	d := oneIssue()
	for i := 0; i < 5000; i++ {
		d.Issues[0].Events = append(d.Issues[0].Events, notify.Event{Kind: "comment", Actor: "Bob", Excerpt: strings.Repeat("x", 100)})
	}
	r := newReceiver(t)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if err := private().Send(context.Background(), channel.KindDiscord, channel.Config{URL: r.URL}, d); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	// One pass allocates a few megabytes; building each prefix, gigabytes.
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 64<<20 {
		t.Errorf("cutting allocated %d MiB", alloc>>20)
	}
	var body struct{ Content string }
	if err := json.Unmarshal(r.only(t).Body, &body); err != nil {
		t.Fatal(err)
	}
	if n := utf8.RuneCountInString(body.Content); n > 2000 {
		t.Errorf("%d characters, limit 2000", n)
	}
	if !strings.HasSuffix(body.Content, "[…and more in your inbox](https://app.example.com/inbox)") {
		t.Errorf("content does not end with the cut notice:\n%s", body.Content)
	}
	lines := strings.Split(body.Content, "\n")
	if last := lines[len(lines)-3]; !strings.HasSuffix(last, strings.Repeat("x", 100)+`"`) {
		t.Errorf("a line was cut in the middle: %q", last)
	}
	if lines[len(lines)-2] != "" {
		t.Errorf("no blank line before the notice: %q", lines[len(lines)-2])
	}
}

type fakeTelegram struct {
	chat int64
	html string
	err  error
}

func (f *fakeTelegram) SendMessage(_ context.Context, chat int64, html string) error {
	f.chat, f.html = chat, html
	return f.err
}

func TestSendTelegram(t *testing.T) {
	tg := &fakeTelegram{}
	s := channel.NewSender(channel.Options{Telegram: tg})
	d := oneIssue()
	d.Issues[0].Title = "A <b> & B"
	if err := s.Send(context.Background(), channel.KindTelegram, channel.Config{ChatID: 42, Username: "anna"}, d); err != nil {
		t.Fatal(err)
	}
	if tg.chat != 42 || !strings.Contains(tg.html, `<b><a href="https://app.example.com/issue/YLK-14">YLK-14</a></b> A &lt;b&gt; &amp; B`) {
		t.Errorf("chat %d, html:\n%s", tg.chat, tg.html)
	}

	tg.err = errors.New(`Post "https://api.telegram.org/bot123:SECRET/sendMessage": boom`)
	err := s.Send(context.Background(), channel.KindTelegram, channel.Config{ChatID: 42}, d)
	var e *channel.Error
	if !errors.As(err, &e) || strings.Contains(e.Text, "SECRET") || strings.Contains(e.Text, "telegram.org") {
		t.Errorf("err = %v, want a *Error without the bot token", err)
	}
	tg.err = &channel.Error{Status: 403, Text: "Forbidden: bot was blocked by the user", Permanent: true}
	if err := s.Send(context.Background(), channel.KindTelegram, channel.Config{ChatID: 42}, d); !errors.As(err, &e) || e.Status != 403 || !e.Permanent {
		t.Errorf("err = %v, want the 403 passed on", err)
	}
}

// TestSendTelegramEscapesHTML sends through the real client to a fake Bot API:
// what people wrote reaches Telegram as text, never as markup, within the
// limit, and a failure does not show the token.
func TestSendTelegramEscapesHTML(t *testing.T) {
	const token = "424242:AAH-secret_token"
	var mu sync.Mutex
	var text string
	status := http.StatusOK
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		text = body.Text
		code := status
		mu.Unlock()
		w.WriteHeader(code)
		_, _ = io.WriteString(w, `{"ok":true,"result":{}}`)
	}))
	t.Cleanup(api.Close)
	s := channel.NewSender(channel.Options{Telegram: telegram.New(token, telegram.Options{BaseURL: api.URL, AllowPrivate: true})})

	d := oneIssue()
	d.Issues[0].Title = `<b>bold</b> & <a href="https://evil.example">x</a>`
	d.Issues[0].Events[2].Excerpt = "<script>alert(1)</script>"
	if err := s.Send(context.Background(), channel.KindTelegram, channel.Config{ChatID: 42}, d); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"<b>bold</b>", "<a href=\"https://evil.example\">", "<script>"} {
		if strings.Contains(text, raw) {
			t.Errorf("the message holds markup that was written by a person: %q in\n%s", raw, text)
		}
	}
	if !strings.Contains(text, "&lt;b&gt;bold&lt;/b&gt; &amp; &lt;a href=") || !strings.Contains(text, "&lt;script&gt;") {
		t.Errorf("text not escaped:\n%s", text)
	}

	// A long digest is cut to Telegram's 4096 characters.
	d = many(20)
	for i := range d.Issues {
		d.Issues[i].Title = strings.Repeat("<é>", 150)
	}
	if err := s.Send(context.Background(), channel.KindTelegram, channel.Config{ChatID: 42}, d); err != nil {
		t.Fatal(err)
	}
	if n := utf8.RuneCountInString(text); n > 4096 {
		t.Errorf("message has %d characters", n)
	}

	// A refusal is shown without the token or the address.
	mu.Lock()
	status = http.StatusForbidden
	mu.Unlock()
	err := s.Send(context.Background(), channel.KindTelegram, channel.Config{ChatID: 42}, oneIssue())
	var e *channel.Error
	if !errors.As(err, &e) || e.Status != 403 || !e.Permanent || strings.Contains(e.Text, "AAH") || strings.Contains(e.Text, api.URL) {
		t.Errorf("err = %#v", err)
	}
}

func TestSendTelegramNotSetUp(t *testing.T) {
	err := channel.NewSender(channel.Options{}).Send(context.Background(), channel.KindTelegram, channel.Config{ChatID: 42}, oneIssue())
	var e *channel.Error
	if !errors.As(err, &e) {
		t.Fatalf("err = %v, want an *Error", err)
	}
	// The bot may be back after a restart: the send is tried again.
	if e.Permanent || e.Text != "Telegram is not set up on this server" {
		t.Errorf("err = %#v, want a retryable error with the fixed text", e)
	}
}

func TestSendBlocksPrivateTarget(t *testing.T) {
	r := newReceiver(t)
	s := channel.NewSender(channel.Options{AllowPrivate: false})
	// https is required, so the loopback address is refused as an address
	// that may not be dialed; http is refused as a setting.
	for _, c := range []channel.Config{{URL: r.URL}, {URL: strings.Replace(r.URL, "http:", "https:", 1)}} {
		err := s.Send(context.Background(), channel.KindSlack, c, oneIssue())
		var e *channel.Error
		if !errors.As(err, &e) {
			t.Fatalf("err = %v, want an *Error", err)
		}
	}
	if r.count() != 0 {
		t.Errorf("%d requests reached the private target", r.count())
	}
}

func TestSendDialGuard(t *testing.T) {
	// A setting that passed validation while private targets were allowed
	// must still not be dialed once they are not: a host name for localhost.
	r := newReceiver(t)
	port := r.URL[strings.LastIndex(r.URL, ":"):]
	s := channel.NewSender(channel.Options{AllowPrivate: false})
	err := s.Send(context.Background(), channel.KindSlack, channel.Config{URL: "https://localhost" + port + "/x"}, oneIssue())
	var e *channel.Error
	if !errors.As(err, &e) || e.Text != "address not allowed" {
		t.Fatalf("err = %v, want address not allowed", err)
	}
	if r.count() != 0 {
		t.Errorf("%d requests reached the private target", r.count())
	}
}

func TestSendNoRedirect(t *testing.T) {
	second := newReceiver(t)
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, second.URL+"/elsewhere", http.StatusFound)
	}))
	t.Cleanup(first.Close)
	err := private().Send(context.Background(), channel.KindDiscord, channel.Config{URL: first.URL + "/hook"}, oneIssue())
	var e *channel.Error
	if !errors.As(err, &e) || e.Status != http.StatusFound || e.Permanent {
		t.Fatalf("err = %#v, want a 302 error that is not permanent", err)
	}
	if second.count() != 0 {
		t.Errorf("the redirect target got %d requests", second.count())
	}
}

func TestSendErrorsHideSecrets(t *testing.T) {
	const path = "/api/webhooks/123/SECRETTOKEN"
	r := newReceiver(t)
	// A receiver that repeats the request in its answer: the answer is not shown.
	r.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(r.status)
		_, _ = io.WriteString(w, "no route for "+req.URL.Path+" with "+req.Header.Get("Authorization")+" at "+req.Host)
	})
	r.status = 500
	ctx := context.Background()
	cases := []struct {
		name   string
		k      channel.Kind
		c      channel.Config
		hidden []string
	}{
		{"discord", channel.KindDiscord, channel.Config{URL: r.URL + path}, []string{"SECRETTOKEN", path}},
		{"ntfy", channel.KindNtfy, channel.Config{Server: r.URL, Topic: "mytopicname", Token: "tk_secret"}, []string{"tk_secret", "mytopicname"}},
		{"webhook", channel.KindWebhook, channel.Config{URL: r.URL + "/in/SECRETTOKEN?key=QUERYSECRET", Secret: "whsec_secret"}, []string{"SECRETTOKEN", "QUERYSECRET", "whsec_secret"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := private().Send(ctx, c.k, c.c, oneIssue())
			var e *channel.Error
			if !errors.As(err, &e) || e.Status != 500 {
				t.Fatalf("err = %v, want a 500 *Error", err)
			}
			for _, h := range append(c.hidden, r.URL) {
				if strings.Contains(e.Text, h) || strings.Contains(err.Error(), h) {
					t.Errorf("error text %q shows %q", e.Text, h)
				}
			}
			if e.Text != "HTTP 500 Internal Server Error" {
				t.Errorf("error text = %q, want the status only", e.Text)
			}
		})
	}
}

func TestSendConnectionErrorHidesAddress(t *testing.T) {
	r := newReceiver(t)
	url := r.URL + "/hooks/SECRETTOKEN"
	r.Close()
	err := private().Send(context.Background(), channel.KindSlack, channel.Config{URL: url}, oneIssue())
	var e *channel.Error
	if !errors.As(err, &e) || e.Status != 0 || e.Permanent {
		t.Fatalf("err = %#v, want a connection *Error", err)
	}
	if e.Text != "connection refused" {
		t.Errorf("error text %q shows the path", e.Text)
	}
}

func TestSendErrorCategories(t *testing.T) {
	ctx := context.Background()
	send := func(s *channel.Sender, url string) *channel.Error {
		t.Helper()
		err := s.Send(ctx, channel.KindSlack, channel.Config{URL: url}, oneIssue())
		var e *channel.Error
		if !errors.As(err, &e) {
			t.Fatalf("err = %v, want an *Error", err)
		}
		return e
	}

	// Network failures are worded by kind, never by the error's own text.
	closed := newReceiver(t)
	closedURL := closed.URL + "/hook/SECRETTOKEN"
	closed.Close()
	port := closedURL[strings.LastIndex(closedURL, ":")+1 : strings.Index(closedURL, "/hook")]
	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(tlsServer.Close)
	dropper := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, _, _ := w.(http.Hijacker).Hijack()
		_ = conn.Close()
	}))
	t.Cleanup(dropper.Close)
	cases := []struct {
		name string
		s    *channel.Sender
		url  string
		want string
	}{
		{"blocked", channel.NewSender(channel.Options{}), "https://localhost:" + port + "/hook/SECRETTOKEN", "address not allowed"},
		{"refused", private(), closedURL, "connection refused"},
		{"unknown host", private(), "https://no-such-host.invalid/hook/SECRETTOKEN", "host not found"},
		{"untrusted certificate", private(), tlsServer.URL + "/hook/SECRETTOKEN", "TLS error"},
		{"dropped", private(), dropper.URL + "/hook/SECRETTOKEN", "connection failed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := send(c.s, c.url)
			if e.Text != c.want || e.Status != 0 {
				t.Errorf("error = %+v, want text %q and no status", e, c.want)
			}
		})
	}

	// HTTP answers are "HTTP <code> <text>" and nothing of the body.
	r := newReceiver(t)
	for status, want := range map[int]string{
		302: "HTTP 302 Found", 400: "HTTP 400 Bad Request", 404: "HTTP 404 Not Found", 418: "HTTP 418 I'm a teapot",
		429: "HTTP 429 Too Many Requests", 503: "HTTP 503 Service Unavailable", 599: "HTTP 599",
	} {
		r.answer(status, "body with SECRETTOKEN")
		if e := send(private(), r.URL+"/hook/SECRETTOKEN"); e.Text != want || e.Status != status {
			t.Errorf("status %d: error = %+v, want text %q", status, e, want)
		}
	}
}

func TestSendNeutralizesSlackMentions(t *testing.T) {
	r := newReceiver(t)
	d := oneIssue()
	d.Issues[0].Title = "ping @channel and @here"
	d.Issues[0].Events[2].Excerpt = "@all please look"
	if err := private().Send(context.Background(), channel.KindSlack, channel.Config{URL: r.URL}, d); err != nil {
		t.Fatal(err)
	}
	var body struct{ Text string }
	if err := json.Unmarshal(r.only(t).Body, &body); err != nil {
		t.Fatal(err)
	}
	for _, mention := range []string{"@channel", "@here", "@all"} {
		if strings.Contains(body.Text, mention) {
			t.Errorf("text still has the mention %q:\n%s", mention, body.Text)
		}
	}
	if !strings.Contains(body.Text, "@\u2060channel") {
		t.Errorf("text lacks the defused mention:\n%s", body.Text)
	}
}

func TestSendPermanence(t *testing.T) {
	r := newReceiver(t)
	for status, permanent := range map[int]bool{
		400: true, 401: true, 403: true, 404: true, 408: false, 429: false, 500: false, 502: false, 503: false,
	} {
		r.answer(status, "")
		err := private().Send(context.Background(), channel.KindDiscord, channel.Config{URL: r.URL}, oneIssue())
		var e *channel.Error
		if !errors.As(err, &e) || e.Status != status || e.Permanent != permanent {
			t.Errorf("status %d: err = %#v, want permanent %v", status, err, permanent)
		}
	}
	for _, status := range []int{200, 201, 202, 204} {
		r.answer(status, "ok")
		if err := private().Send(context.Background(), channel.KindSlack, channel.Config{URL: r.URL}, oneIssue()); err != nil {
			t.Errorf("status %d: %v", status, err)
		}
	}
}

func TestSendTimesOut(t *testing.T) {
	done := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		select {
		case <-req.Context().Done():
		case <-done:
		}
	}))
	t.Cleanup(slow.Close)
	t.Cleanup(func() { close(done) })
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := private().Send(ctx, channel.KindSlack, channel.Config{URL: slow.URL}, oneIssue())
	var e *channel.Error
	if !errors.As(err, &e) || e.Permanent || e.Text != "timed out" {
		t.Errorf("err = %#v, want a timeout that is not permanent", err)
	}
}
