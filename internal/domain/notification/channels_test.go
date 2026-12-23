package notification_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/domain/notification"
	chn "github.com/askuksov/yalkos/internal/notify/channel"
	"github.com/askuksov/yalkos/internal/webhook/delivery"
)

// channelEnv is an env whose channels can reach the test receivers on
// loopback.
func channelEnv(t *testing.T) env {
	t.Helper()
	return newEnv(t, notification.Options{
		Channels:     chn.NewSender(chn.Options{AllowPrivate: true}),
		AllowPrivate: true,
		BaseURL:      "https://yalkos.example.com",
	})
}

type received struct {
	Path   string
	Header http.Header
	Body   []byte
}

// receiver answers every request with status and keeps what it got.
type receiver struct {
	*httptest.Server
	mu     sync.Mutex
	status int
	reply  string
	got    []received
}

func newReceiver(t *testing.T) *receiver {
	t.Helper()
	r := &receiver{status: http.StatusNoContent}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.got = append(r.got, received{req.URL.Path, req.Header.Clone(), body})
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

func (r *receiver) last(t *testing.T) received {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.got) == 0 {
		t.Fatal("the receiver got no request")
	}
	return r.got[len(r.got)-1]
}

func (e env) addChannel(t *testing.T, user account.User, in notification.ChannelInput) (notification.Channel, string) {
	t.Helper()
	c, secret, err := e.svc.CreateChannel(context.Background(), user.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	return c, secret
}

func discord(url string) notification.ChannelInput {
	return notification.ChannelInput{Kind: chn.KindDiscord, URL: url}
}

func wantInput(t *testing.T, err error, field string, reason kit.Reason) {
	t.Helper()
	var in *kit.InputError
	if !errors.As(err, &in) || in.Field != field || in.Reason != reason {
		t.Fatalf("err = %#v, want input error %s/%s", err, field, reason)
	}
}

func TestChannelLimitTen(t *testing.T) {
	e := channelEnv(t)
	for i := 0; i < notification.MaxChannels; i++ {
		e.addChannel(t, e.a, discord(fmt.Sprintf("https://discord.com/api/webhooks/%d/tok", i)))
	}
	_, _, err := e.svc.CreateChannel(context.Background(), e.a.ID, discord("https://discord.com/api/webhooks/99/tok"))
	wantInput(t, err, "kind", kit.ReasonTooMany)

	e.addChannel(t, e.b, discord("https://discord.com/api/webhooks/1/tok")) // the limit is per person
	list, err := e.svc.Channels(context.Background(), e.a.ID)
	if err != nil || len(list) != notification.MaxChannels {
		t.Fatalf("%d channels, err %v, want %d", len(list), err, notification.MaxChannels)
	}

	// Deleting one makes room.
	if err := e.svc.DeleteChannel(context.Background(), e.a.ID, list[0].ID); err != nil {
		t.Fatal(err)
	}
	e.addChannel(t, e.a, discord("https://discord.com/api/webhooks/100/tok"))
}

func TestChannelLimitHoldsUnderConcurrentCreates(t *testing.T) {
	e := channelEnv(t)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _ = e.svc.CreateChannel(context.Background(), e.a.ID, discord(fmt.Sprintf("https://discord.com/api/webhooks/%d/tok", i)))
		}()
	}
	wg.Wait()
	list, err := e.svc.Channels(context.Background(), e.a.ID)
	if err != nil || len(list) != notification.MaxChannels {
		t.Fatalf("%d channels, err %v, want exactly %d", len(list), err, notification.MaxChannels)
	}
}

func TestChannelReadIsMasked(t *testing.T) {
	e := channelEnv(t)
	d, _ := e.addChannel(t, e.a, discord("https://discord.com/api/webhooks/123/SECRETTOKEN"))
	n, _ := e.addChannel(t, e.a, notification.ChannelInput{Kind: chn.KindNtfy, Topic: "alerts", Token: "tk_secret"})
	w, secret := e.addChannel(t, e.a, notification.ChannelInput{Kind: chn.KindWebhook, URL: "https://example.com/hook/PATHTOKEN?k=QUERYTOKEN"})
	s, _ := e.addChannel(t, e.a, notification.ChannelInput{Kind: chn.KindSlack, URL: "https://hooks.slack.com/services/T0/B0/SLACKTOKEN"})

	list, err := e.svc.Channels(context.Background(), e.a.ID)
	if err != nil || len(list) != 4 {
		t.Fatalf("channels = %v, %v", list, err)
	}
	raw, _ := json.Marshal(append(list, d, n, w, s))
	for _, hidden := range []string{"SECRETTOKEN", "tk_secret", secret, "PATHTOKEN", "QUERYTOKEN", "SLACKTOKEN", "/123/"} {
		if strings.Contains(string(raw), hidden) {
			t.Errorf("channels show %q: %s", hidden, raw)
		}
	}
	for i, want := range []string{"discord.com/api/webhooks/…", "ntfy.sh/alerts", "example.com/…", "hooks.slack.com/…"} {
		if list[i].Target != want {
			t.Errorf("channel %d target = %q, want %q", i, list[i].Target, want)
		}
	}
	if list[1].Name != "ntfy" || list[0].Name != "Discord" {
		t.Errorf("default names = %q, %q", list[0].Name, list[1].Name)
	}
}

func TestWebhookSecretOnlyOnCreate(t *testing.T) {
	e := channelEnv(t)
	r := newReceiver(t)
	c, secret := e.addChannel(t, e.a, notification.ChannelInput{Kind: chn.KindWebhook, Name: " Ops ", URL: r.URL + "/in"})
	if _, err := hex.DecodeString(secret); err != nil || len(secret) != 64 {
		t.Fatalf("secret = %q, want 32 bytes in hex", secret)
	}
	if c.Name != "Ops" {
		t.Errorf("name = %q, want it trimmed", c.Name)
	}
	if _, other := e.addChannel(t, e.a, notification.ChannelInput{Kind: chn.KindWebhook, URL: r.URL + "/in"}); other == secret {
		t.Error("two channels got the same secret")
	}
	if _, plain := e.addChannel(t, e.a, discord(r.URL)); plain != "" {
		t.Errorf("a discord channel returned the secret %q", plain)
	}

	renamed, err := e.svc.RenameChannel(context.Background(), e.a.ID, c.ID, "Pager")
	if err != nil {
		t.Fatal(err)
	}
	listed, _ := e.svc.Channels(context.Background(), e.a.ID)
	for _, got := range append(listed, renamed) {
		if raw, _ := json.Marshal(got); strings.Contains(string(raw), secret) {
			t.Errorf("a read shows the secret: %s", raw)
		}
	}

	// The stored secret is the one that signs.
	res, err := e.svc.TestChannel(context.Background(), e.a.ID, c.ID)
	if err != nil || !res.OK {
		t.Fatalf("test = %+v, %v", res, err)
	}
	g := r.last(t)
	if g.Header.Get("Yalkos-Signature") != delivery.Sign(secret, g.Body) {
		t.Error("the test body is not signed with the secret shown at creation")
	}
}

func TestTestSendUpdatesStatus(t *testing.T) {
	e := channelEnv(t)
	r := newReceiver(t)
	c, _ := e.addChannel(t, e.a, discord(r.URL+"/api/webhooks/1/SECRETTOKEN"))
	if c.LastSuccessAt != nil || c.LastErrorAt != nil || c.LastError != nil {
		t.Fatalf("a new channel has a status: %+v", c)
	}

	res, err := e.svc.TestChannel(context.Background(), e.a.ID, c.ID)
	if err != nil || !res.OK || res.Error != "" {
		t.Fatalf("test = %+v, %v, want ok", res, err)
	}
	var body struct{ Content string }
	if err := json.Unmarshal(r.last(t).Body, &body); err != nil || !strings.Contains(body.Content, "Test notification from Yalkos") {
		t.Errorf("test message = %q, %v", body.Content, err)
	}
	got := e.channelOf(t, e.a, c.ID)
	if got.LastSuccessAt == nil || got.LastErrorAt != nil || got.LastError != nil {
		t.Errorf("after success: %+v", got)
	}

	r.answer(500, "oops /api/webhooks/1/SECRETTOKEN")
	res, err = e.svc.TestChannel(context.Background(), e.a.ID, c.ID)
	if err != nil || res.OK || !strings.HasPrefix(res.Error, "HTTP 500") {
		t.Fatalf("test = %+v, %v, want a 500", res, err)
	}
	if strings.Contains(res.Error, "SECRETTOKEN") {
		t.Errorf("the error shows the token: %q", res.Error)
	}
	got = e.channelOf(t, e.a, c.ID)
	if got.LastErrorAt == nil || got.LastError == nil || *got.LastError != res.Error || got.LastSuccessAt == nil {
		t.Errorf("after failure: %+v", got)
	}
}

func (e env) channelOf(t *testing.T, user account.User, id uuid.UUID) notification.Channel {
	t.Helper()
	list, err := e.svc.Channels(context.Background(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("channel %s not listed", id)
	return notification.Channel{}
}

func TestDeleteChannelDropsPrefs(t *testing.T) {
	e := channelEnv(t)
	ctx := context.Background()
	gone, _ := e.addChannel(t, e.a, discord("https://discord.com/api/webhooks/1/a"))
	kept, _ := e.addChannel(t, e.a, discord("https://discord.com/api/webhooks/2/b"))
	if n := e.prefRows(t, e.a); n != 0 {
		t.Fatalf("a new channel stored %d choices, want none (defaults)", n)
	}
	for _, c := range []notification.Channel{gone, kept} {
		if _, err := e.svc.SetPref(ctx, e.a.ID, notification.CategoryComments, notification.Target(c.ID.String()), true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.SetPref(ctx, e.a.ID, notification.CategoryComments, notification.TargetInbox, false); err != nil {
		t.Fatal(err)
	}
	if n := e.prefRows(t, e.a); n != 3 {
		t.Fatalf("%d choices stored, want 3", n)
	}

	if err := e.svc.DeleteChannel(ctx, e.a.ID, gone.ID); err != nil {
		t.Fatal(err)
	}
	if n := e.prefRows(t, e.a); n != 2 {
		t.Errorf("%d choices left, want 2: the deleted channel's must go, the others stay", n)
	}
	var left int
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM notification_prefs WHERE target = $1`, gone.ID.String()).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d choices for the deleted channel, %v", left, err)
	}
	if err := e.svc.DeleteChannel(ctx, e.a.ID, gone.ID); !errors.Is(err, kit.ErrNotFound) {
		t.Errorf("deleting twice = %v, want not found", err)
	}
}

func (e env) prefRows(t *testing.T, user account.User) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM notification_prefs WHERE user_id = $1`, user.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestChannelsArePerViewer(t *testing.T) {
	e := channelEnv(t)
	ctx := context.Background()
	r := newReceiver(t)
	mine, _ := e.addChannel(t, e.a, discord(r.URL))

	if list, err := e.svc.Channels(ctx, e.b.ID); err != nil || len(list) != 0 {
		t.Errorf("b sees %v, %v", list, err)
	}
	if _, err := e.svc.RenameChannel(ctx, e.b.ID, mine.ID, "mine now"); !errors.Is(err, kit.ErrNotFound) {
		t.Errorf("rename by b = %v, want not found", err)
	}
	if _, err := e.svc.TestChannel(ctx, e.b.ID, mine.ID); !errors.Is(err, kit.ErrNotFound) {
		t.Errorf("test by b = %v, want not found", err)
	}
	if err := e.svc.DeleteChannel(ctx, e.b.ID, mine.ID); !errors.Is(err, kit.ErrNotFound) {
		t.Errorf("delete by b = %v, want not found", err)
	}
	if _, err := e.svc.SetPref(ctx, e.b.ID, notification.CategoryComments, notification.Target(mine.ID.String()), true); err == nil {
		t.Error("b could set a choice for a's channel")
	}
	if got := e.channelOf(t, e.a, mine.ID); got.Name != "Discord" || got.LastSuccessAt != nil {
		t.Errorf("a's channel changed: %+v", got)
	}
	if n := len(r.got); n != 0 {
		t.Errorf("b's test reached the receiver %d times", n)
	}
}

func TestCreateChannelChecksInput(t *testing.T) {
	e := newEnv(t, notification.Options{}) // private targets not allowed
	ctx := context.Background()
	cases := []struct {
		name   string
		in     notification.ChannelInput
		field  string
		reason kit.Reason
	}{
		{"telegram is not made here", notification.ChannelInput{Kind: chn.KindTelegram}, "kind", kit.ReasonNotAllowed},
		{"http refused", discord("http://discord.com/api/webhooks/1/a"), "url", kit.ReasonInvalidFormat},
		{"loopback refused", discord("https://127.0.0.1/x"), "url", kit.ReasonNotAllowed},
		{"no url", notification.ChannelInput{Kind: chn.KindSlack}, "url", kit.ReasonRequired},
		{"bad topic", notification.ChannelInput{Kind: chn.KindNtfy, Topic: "no spaces"}, "topic", kit.ReasonInvalidFormat},
		{"long name", notification.ChannelInput{Kind: chn.KindDiscord, URL: "https://discord.com/x", Name: strings.Repeat("n", 101)}, "name", kit.ReasonTooLong},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := e.svc.CreateChannel(ctx, e.a.ID, c.in)
			wantInput(t, err, c.field, c.reason)
		})
	}
	if list, _ := e.svc.Channels(ctx, e.a.ID); len(list) != 0 {
		t.Errorf("rejected input stored %d channels", len(list))
	}

	n, _ := e.addChannel(t, e.a, notification.ChannelInput{Kind: chn.KindNtfy, Topic: "alerts"})
	if n.Target != "ntfy.sh/alerts" {
		t.Errorf("default server not used: %q", n.Target)
	}
	if _, err := e.svc.RenameChannel(ctx, e.a.ID, n.ID, "  "); err == nil {
		t.Error("renamed to a blank name")
	}
}

func TestTestChannelNeedsSender(t *testing.T) {
	e := newEnv(t, notification.Options{})
	c, _ := e.addChannel(t, e.a, discord("https://discord.com/api/webhooks/1/a"))
	res, err := e.svc.TestChannel(context.Background(), e.a.ID, c.ID)
	if err != nil || res.OK || res.Error == "" {
		t.Errorf("test = %+v, %v, want a reported failure", res, err)
	}
}
