package notification_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/notification"
	chn "github.com/askuksov/yalkos/internal/notify/channel"
	"github.com/askuksov/yalkos/internal/notify/telegram"
	"github.com/askuksov/yalkos/internal/store/q"
)

const (
	botToken = "424242:AAH-fake_bot_TOKEN"
	botName  = "yalkos_bot"
)

// sentMessage is a message the fake Bot API was asked to send.
type sentMessage struct {
	Token string
	Chat  int64
	Text  string
}

// fakeAPI is a Bot API on loopback. Updates pushed to it are handed out by
// getUpdates from the offset asked for on, like Telegram does.
type fakeAPI struct {
	*httptest.Server
	mu      sync.Mutex
	updates []map[string]any
	nextID  int64
	polled  map[string][]int64 // offsets of getUpdates calls, by token
	sent    []sentMessage
	// failures are answered, one per getUpdates call, before updates are.
	failures []int
	// sendStatus, when set, is the status answered to sendMessage.
	sendStatus int
	// hold, when set, makes sendMessage answer nothing until the caller gives
	// up; held is told when such a call arrives.
	hold bool
	held chan struct{}
}

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{nextID: 100, polled: map[string][]int64{}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	rest, ok := strings.CutPrefix(r.URL.Path, "/bot")
	token, method, _ := strings.Cut(rest, "/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	var body struct {
		Offset int64  `json:"offset"`
		ChatID int64  `json:"chat_id"`
		Text   string `json:"text"`
	}
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &body)
	w.Header().Set("Content-Type", "application/json")
	switch method {
	case "getMe":
		_, _ = io.WriteString(w, `{"ok":true,"result":{"id":424242,"username":"`+botName+`"}}`)
	case "getUpdates":
		f.mu.Lock()
		f.polled[token] = append(f.polled[token], body.Offset)
		if len(f.failures) > 0 {
			code := f.failures[0]
			f.failures = f.failures[1:]
			f.mu.Unlock()
			w.WriteHeader(code)
			_, _ = fmt.Fprintf(w, `{"ok":false,"error_code":%d,"description":"Conflict: terminated by other getUpdates request"}`, code)
			return
		}
		var out []map[string]any
		for _, u := range f.updates {
			if u["update_id"].(int64) >= body.Offset {
				out = append(out, u)
			}
		}
		f.mu.Unlock()
		if len(out) == 0 {
			// A long poll with nothing to say.
			select {
			case <-time.After(10 * time.Millisecond):
			case <-r.Context().Done():
			}
			_, _ = io.WriteString(w, `{"ok":true,"result":[]}`)
			return
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "result": out})
		_, _ = w.Write(b)
	case "sendMessage":
		f.mu.Lock()
		if f.hold {
			held := f.held
			f.mu.Unlock()
			select {
			case held <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			return
		}
		f.sent = append(f.sent, sentMessage{token, body.ChatID, body.Text})
		status := f.sendStatus
		f.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, `{"ok":false,"error_code":%d,"description":"Forbidden: bot was blocked by the user"}`, status)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":1}}`)
	default:
		http.NotFound(w, r)
	}
}

// push adds a message of a chat and returns its update id.
func (f *fakeAPI) push(chat int64, chatType, username, text string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	f.updates = append(f.updates, map[string]any{
		"update_id": f.nextID,
		"message": map[string]any{
			"text": text, "chat": map[string]any{"id": chat, "type": chatType, "username": username},
			"from": map[string]any{"username": username},
		},
	})
	return f.nextID
}

func (f *fakeAPI) messages() []sentMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentMessage(nil), f.sent...)
}

func (f *fakeAPI) offsets(token string) []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int64(nil), f.polled[token]...)
}

// replyTo waits for the n-th message sent to a chat and returns its text.
func (f *fakeAPI) replyTo(t *testing.T, chat int64, n int) string {
	t.Helper()
	var text string
	eventually(t, fmt.Sprintf("reply %d to chat %d", n, chat), func() bool {
		i := 0
		for _, m := range f.messages() {
			if m.Chat == chat {
				if i++; i == n {
					text = m.Text
					return true
				}
			}
		}
		return false
	})
	return text
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// logBuffer is a log destination that can be read while it is written.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// tgEnv is a workspace with a bot: svc has the bot's name and a clock the test
// can move.
type tgEnv struct {
	env
	api  *fakeAPI
	svc  *notification.Service
	log  *logBuffer
	mu   sync.Mutex
	skew time.Duration
}

func newTG(t *testing.T) *tgEnv {
	t.Helper()
	x := &tgEnv{env: channelEnv(t), api: newFakeAPI(t), log: &logBuffer{}}
	x.svc = x.service()
	return x
}

func (x *tgEnv) now() time.Time {
	x.mu.Lock()
	defer x.mu.Unlock()
	return time.Now().Add(x.skew)
}

// later moves the clock of the services made by x forward.
func (x *tgEnv) later(d time.Duration) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.skew += d
}

func (x *tgEnv) service() *notification.Service {
	return notification.New(x.pool, notification.Options{
		Now: x.now, TelegramBot: botName,
		Telegram: notification.TelegramTiming{PollTimeout: time.Second, LockRetry: 10 * time.Millisecond, Backoff: 10 * time.Millisecond},
	})
}

func (x *tgEnv) client(token string) *telegram.Client {
	return telegram.New(token, telegram.Options{BaseURL: x.api.URL, AllowPrivate: true})
}

// run starts a poller and returns what stops it, waiting until it is done.
func (x *tgEnv) run(t *testing.T, svc *notification.Service, token string) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	logger := slog.New(slog.NewTextHandler(x.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	go func() {
		defer close(done)
		svc.RunTelegram(ctx, x.client(token), botName, logger)
	}()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Error("the poller did not stop")
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

// codeOf is the code of a link.
func codeOf(t *testing.T, link string) string {
	t.Helper()
	code, ok := strings.CutPrefix(link, "https://t.me/"+botName+"?start=")
	if !ok || code == "" {
		t.Fatalf("link = %q", link)
	}
	return code
}

func (x *tgEnv) link(t *testing.T, user account.User) string {
	t.Helper()
	link, err := x.svc.CreateTelegramLink(context.Background(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	return codeOf(t, link)
}

func (x *tgEnv) telegramChannels(t *testing.T, user account.User) []notification.Channel {
	t.Helper()
	var out []notification.Channel
	list, err := x.svc.Channels(context.Background(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list {
		if c.Kind == chn.KindTelegram {
			out = append(out, c)
		}
	}
	return out
}

const (
	msgExpired = "This link has expired. Open Yalkos to get a new one."
	msgHelp    = "Use the link from Yalkos settings to connect."
)

func TestTelegramLinkCreatesChannel(t *testing.T) {
	x := newTG(t)
	x.run(t, x.svc, botToken)
	code := x.link(t, x.a)

	// Only the hash of the code is kept.
	var n int
	hash := sha256.Sum256([]byte(code))
	if err := x.pool.QueryRow(context.Background(), `SELECT count(*) FROM telegram_link_codes WHERE code_hash = $1 AND user_id = $2`, hash[:], x.a.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("hashed code rows = %d, err %v", n, err)
	}
	if err := x.pool.QueryRow(context.Background(), `SELECT count(*) FROM telegram_link_codes WHERE code_hash = $1`, []byte(code)).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the code is stored as it is: %d rows, err %v", n, err)
	}

	x.api.push(42, "private", "anna", "/start "+code)
	if got, want := x.api.replyTo(t, 42, 1), "Connected to Yalkos as "+x.a.Name+"."; got != want {
		t.Errorf("reply = %q, want %q", got, want)
	}
	list := x.telegramChannels(t, x.a)
	if len(list) != 1 || list[0].Name != "Telegram @anna" || list[0].Target != "@anna" {
		t.Fatalf("channels = %+v", list)
	}
	var cfg chn.Config
	var raw []byte
	if err := x.pool.QueryRow(context.Background(), `SELECT config FROM notification_channels WHERE id = $1`, list[0].ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &cfg); err != nil || cfg.ChatID != 42 || cfg.Username != "anna" {
		t.Errorf("config = %s, err %v", raw, err)
	}
	if err := x.pool.QueryRow(context.Background(), `SELECT count(*) FROM telegram_link_codes`).Scan(&n); err != nil || n != 0 {
		t.Errorf("the used code is kept: %d rows, err %v", n, err)
	}
	if len(x.telegramChannels(t, x.b)) != 0 {
		t.Error("another person got the channel")
	}
}

func TestTelegramLinkWithBotNameAndNoUsername(t *testing.T) {
	x := newTG(t)
	x.run(t, x.svc, botToken)
	x.api.push(7, "private", "", "/start@"+botName+" "+x.link(t, x.a))
	x.api.replyTo(t, 7, 1)
	list := x.telegramChannels(t, x.a)
	if len(list) != 1 || list[0].Name != "Telegram" || list[0].Target != "Telegram" {
		t.Fatalf("channels = %+v", list)
	}
}

func TestTelegramLinkTwiceFromOneChat(t *testing.T) {
	x := newTG(t)
	x.run(t, x.svc, botToken)
	x.api.push(42, "private", "anna", "/start "+x.link(t, x.a))
	x.api.push(42, "private", "anna", "/start "+x.link(t, x.a))
	if got := x.api.replyTo(t, 42, 2); !strings.HasPrefix(got, "Connected to Yalkos") {
		t.Errorf("second reply = %q", got)
	}
	if n := len(x.telegramChannels(t, x.a)); n != 1 {
		t.Errorf("%d channels, want 1", n)
	}
}

func TestTelegramLinkWhenTheListIsFull(t *testing.T) {
	x := newTG(t)
	for i := 0; i < notification.MaxChannels; i++ {
		x.addChannel(t, x.a, discord(fmt.Sprintf("https://discord.com/api/webhooks/%d/tok", i)))
	}
	x.run(t, x.svc, botToken)
	x.api.push(42, "private", "anna", "/start "+x.link(t, x.a))
	if got := x.api.replyTo(t, 42, 1); !strings.Contains(got, "too many channels") {
		t.Errorf("reply = %q", got)
	}
	if n := len(x.telegramChannels(t, x.a)); n != 0 {
		t.Errorf("%d telegram channels", n)
	}
}

func TestTelegramExpiredCode(t *testing.T) {
	x := newTG(t)
	x.run(t, x.svc, botToken)
	code := x.link(t, x.a)
	x.later(16 * time.Minute)
	x.api.push(42, "private", "anna", "/start "+code)
	if got := x.api.replyTo(t, 42, 1); got != msgExpired {
		t.Errorf("reply = %q", got)
	}
	if n := len(x.telegramChannels(t, x.a)); n != 0 {
		t.Errorf("%d channels from an expired code", n)
	}
}

func TestTelegramCodeJustBeforeExpiry(t *testing.T) {
	x := newTG(t)
	x.run(t, x.svc, botToken)
	code := x.link(t, x.a)
	x.later(14 * time.Minute)
	x.api.push(42, "private", "anna", "/start "+code)
	if got := x.api.replyTo(t, 42, 1); !strings.HasPrefix(got, "Connected") {
		t.Errorf("reply = %q", got)
	}
}

func TestTelegramUnknownCode(t *testing.T) {
	x := newTG(t)
	x.run(t, x.svc, botToken)
	x.api.push(42, "private", "anna", "/start nonsense")
	x.api.push(42, "private", "anna", "/start "+strings.Repeat("x", 500))
	if got := x.api.replyTo(t, 42, 1); got != msgExpired {
		t.Errorf("reply = %q", got)
	}
	if got := x.api.replyTo(t, 42, 2); got != msgExpired {
		t.Errorf("reply = %q", got)
	}
}

func TestTelegramCodeSingleUse(t *testing.T) {
	x := newTG(t)
	x.run(t, x.svc, botToken)
	code := x.link(t, x.a)
	x.api.push(42, "private", "anna", "/start "+code)
	x.api.push(43, "private", "mallory", "/start "+code)
	if got := x.api.replyTo(t, 42, 1); !strings.HasPrefix(got, "Connected") {
		t.Errorf("first reply = %q", got)
	}
	if got := x.api.replyTo(t, 43, 1); got != msgExpired {
		t.Errorf("second reply = %q", got)
	}
	if list := x.telegramChannels(t, x.a); len(list) != 1 || list[0].Target != "@anna" {
		t.Errorf("channels = %+v", list)
	}
}

func TestTelegramNewLinkReplacesTheOldOne(t *testing.T) {
	x := newTG(t)
	x.run(t, x.svc, botToken)
	old := x.link(t, x.a)
	fresh := x.link(t, x.a)
	x.api.push(42, "private", "anna", "/start "+old)
	if got := x.api.replyTo(t, 42, 1); got != msgExpired {
		t.Errorf("old code: reply = %q", got)
	}
	x.api.push(42, "private", "anna", "/start "+fresh)
	if got := x.api.replyTo(t, 42, 2); !strings.HasPrefix(got, "Connected") {
		t.Errorf("new code: reply = %q", got)
	}
}

func TestTelegramLinkCodesAreRandom(t *testing.T) {
	x := newTG(t)
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		c := x.link(t, x.a)
		if len(c) < 20 || seen[c] {
			t.Fatalf("code %q is short or repeated", c)
		}
		seen[c] = true
	}
}

func TestTelegramHelpReply(t *testing.T) {
	x := newTG(t)
	x.run(t, x.svc, botToken)
	x.api.push(42, "private", "anna", "hello")
	x.api.push(42, "private", "anna", "/start")
	x.api.push(42, "private", "anna", "/help")
	for i := 1; i <= 3; i++ {
		if got := x.api.replyTo(t, 42, i); got != msgHelp {
			t.Errorf("reply %d = %q", i, got)
		}
	}
}

func TestTelegramStopRemovesChannels(t *testing.T) {
	x := newTG(t)
	x.run(t, x.svc, botToken)
	// Two people linked the same chat, a third another chat.
	for _, l := range []struct {
		chat int64
		user account.User
	}{{42, x.a}, {42, x.b}, {43, x.c}} {
		x.api.push(l.chat, "private", "anna", "/start "+x.link(t, l.user))
	}
	x.api.replyTo(t, 42, 2)
	x.api.replyTo(t, 43, 1)
	ch := x.telegramChannels(t, x.a)
	if len(ch) != 1 {
		t.Fatalf("channels of a = %+v", ch)
	}
	if _, err := x.svc.SetPref(context.Background(), x.a.ID, notification.CategoryComments, notification.Target(ch[0].ID.String()), true); err != nil {
		t.Fatal(err)
	}

	x.api.push(42, "private", "anna", "/stop")
	if got := x.api.replyTo(t, 42, 3); got != "Disconnected." {
		t.Errorf("reply = %q", got)
	}
	if len(x.telegramChannels(t, x.a)) != 0 || len(x.telegramChannels(t, x.b)) != 0 {
		t.Error("channels of the chat are left")
	}
	if len(x.telegramChannels(t, x.c)) != 1 {
		t.Error("the channel of another chat was removed")
	}
	var n int
	if err := x.pool.QueryRow(context.Background(), `SELECT count(*) FROM notification_prefs WHERE target = $1`, ch[0].ID.String()).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d choices left for the removed channel, err %v", n, err)
	}
}

func TestTelegramStopWithoutChannel(t *testing.T) {
	x := newTG(t)
	x.run(t, x.svc, botToken)
	x.api.push(99, "private", "nobody", "/stop")
	if got := x.api.replyTo(t, 99, 1); got != "Disconnected." {
		t.Errorf("reply = %q", got)
	}
}

func TestTelegramIgnoresGroups(t *testing.T) {
	x := newTG(t)
	x.run(t, x.svc, botToken)
	code := x.link(t, x.a)
	for _, kind := range []string{"group", "supergroup", "channel"} {
		x.api.push(-100, kind, "", "/start "+code)
		x.api.push(-100, kind, "", "/stop")
		x.api.push(-100, kind, "", "hello")
	}
	// A message after the groups': once it is answered the others were handled.
	x.api.push(42, "private", "anna", "hello")
	x.api.replyTo(t, 42, 1)
	for _, m := range x.api.messages() {
		if m.Chat == -100 {
			t.Errorf("answered a group: %+v", m)
		}
	}
	if n := len(x.telegramChannels(t, x.a)); n != 0 {
		t.Errorf("%d channels from a group", n)
	}
	// The code is still good for a private chat.
	x.api.push(42, "private", "anna", "/start "+code)
	if got := x.api.replyTo(t, 42, 2); !strings.HasPrefix(got, "Connected") {
		t.Errorf("reply = %q", got)
	}
}

func TestTelegramOffsetPersisted(t *testing.T) {
	x := newTG(t)
	stop := x.run(t, x.svc, botToken)
	x.api.push(42, "private", "anna", "hello")
	last := x.api.push(42, "private", "anna", "hello again")
	x.api.replyTo(t, 42, 2)
	eventually(t, "the offset to be saved", func() bool {
		var off int64
		err := x.pool.QueryRow(context.Background(), `SELECT update_offset FROM telegram_state WHERE id = 1`).Scan(&off)
		return err == nil && off == last+1
	})
	stop()

	// A new process: it asks after the last update it handled, and does not
	// answer the old messages again.
	before := len(x.api.messages())
	x.run(t, x.service(), botToken)
	eventually(t, "the restarted poller to poll", func() bool {
		offs := x.api.offsets(botToken)
		return offs[len(offs)-1] == last+1
	})
	x.api.push(42, "private", "anna", "one more")
	x.api.replyTo(t, 42, 3)
	if n := len(x.api.messages()) - before; n != 1 {
		t.Errorf("%d replies after the restart, want 1", n)
	}
}

// telegramOffsetRow is the saved offset; zero when there is none.
func (x *tgEnv) telegramOffsetRow(t *testing.T) int64 {
	t.Helper()
	var off int64
	err := x.pool.QueryRow(context.Background(), `SELECT update_offset FROM telegram_state WHERE id = 1`).Scan(&off)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	return off
}

func TestTelegramStoppedWhileHandlingAsksAgain(t *testing.T) {
	x := newTG(t)
	x.api.mu.Lock()
	x.api.hold, x.api.held = true, make(chan struct{}, 1)
	held := x.api.held
	x.api.mu.Unlock()
	stop := x.run(t, x.svc, botToken)
	id := x.api.push(42, "private", "anna", "hello")
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("the reply was not tried")
	}
	// A deploy stops the poller while it replies.
	stop()
	if off := x.telegramOffsetRow(t); off > id {
		t.Fatalf("offset %d saved past the update %d that got no reply", off, id)
	}

	x.api.mu.Lock()
	x.api.hold = false
	x.api.mu.Unlock()
	x.run(t, x.service(), botToken)
	if got := x.api.replyTo(t, 42, 1); got != msgHelp {
		t.Errorf("reply after the restart = %q, want %q", got, msgHelp)
	}
}

// A link stored before the poller stopped is not handled again: the reply
// may be lost, but a replay would find the code spent and say it expired.
func TestTelegramStoppedAfterLinkingIsNotReplayed(t *testing.T) {
	x := newTG(t)
	x.api.mu.Lock()
	x.api.hold, x.api.held = true, make(chan struct{}, 1)
	held := x.api.held
	x.api.mu.Unlock()
	stop := x.run(t, x.svc, botToken)
	code := x.link(t, x.a)
	id := x.api.push(42, "private", "anna", "/start "+code)
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("the reply was not tried")
	}
	// A deploy stops the poller while it confirms the link.
	stop()
	if off := x.telegramOffsetRow(t); off <= id {
		t.Fatalf("offset %d not saved past the linked update %d", off, id)
	}
	if list := x.telegramChannels(t, x.a); len(list) != 1 {
		t.Fatalf("channels = %+v, want the one for chat 42", list)
	}

	x.api.mu.Lock()
	x.api.hold = false
	x.api.mu.Unlock()
	x.run(t, x.service(), botToken)
	x.api.push(42, "private", "anna", "hello")
	if got := x.api.replyTo(t, 42, 1); got != msgHelp {
		t.Errorf("first reply after the restart = %q, want %q", got, msgHelp)
	}
}

func TestTelegramOffsetNeverGoesBack(t *testing.T) {
	x := newTG(t)
	ctx := context.Background()
	db := q.New(x.pool)
	for _, off := range []int64{100, 50, 120, 7} {
		if err := db.SetTelegramOffset(ctx, off); err != nil {
			t.Fatal(err)
		}
	}
	if off := x.telegramOffsetRow(t); off != 120 {
		t.Errorf("offset = %d, want 120", off)
	}
}

func TestTelegramOffsetFollowsUpdatesWeIgnore(t *testing.T) {
	x := newTG(t)
	x.run(t, x.svc, botToken)
	last := x.api.push(-5, "group", "", "hello")
	eventually(t, "the offset to move past the group message", func() bool {
		var off int64
		err := x.pool.QueryRow(context.Background(), `SELECT update_offset FROM telegram_state WHERE id = 1`).Scan(&off)
		return err == nil && off == last+1
	})
}

func TestTelegramSecondPollerWaits(t *testing.T) {
	x := newTG(t)
	const other = "777:other-bot-token"
	stopFirst := x.run(t, x.svc, botToken)
	eventually(t, "the first poller to poll", func() bool { return len(x.api.offsets(botToken)) > 0 })

	x.run(t, x.service(), other)
	time.Sleep(300 * time.Millisecond) // many retries of 10 ms
	if n := len(x.api.offsets(other)); n != 0 {
		t.Fatalf("the second poller called getUpdates %d times while the first held the lock", n)
	}

	// When the first stops, the second takes over.
	stopFirst()
	eventually(t, "the second poller to take over", func() bool { return len(x.api.offsets(other)) > 0 })
}

func TestTelegramConflictIsLoggedOnce(t *testing.T) {
	x := newTG(t)
	x.api.mu.Lock()
	x.api.failures = []int{409, 409, 409, 500}
	x.api.mu.Unlock()
	x.run(t, x.svc, botToken)
	x.api.push(42, "private", "anna", "hello")
	// The bot recovers and answers.
	x.api.replyTo(t, 42, 1)
	conflicts := strings.Count(x.log.String(), "another process is polling")
	if conflicts != 1 {
		t.Errorf("the conflict was logged %d times:\n%s", conflicts, x.log)
	}
	if strings.Contains(x.log.String(), botToken) || strings.Contains(x.log.String(), "AAH-fake") {
		t.Errorf("the log shows the token:\n%s", x.log)
	}
}

func TestTelegramLogsHideSecrets(t *testing.T) {
	x := newTG(t)
	x.api.mu.Lock()
	x.api.sendStatus = http.StatusForbidden
	x.api.mu.Unlock()
	x.run(t, x.svc, botToken)
	code := x.link(t, x.a)
	x.api.push(42, "private", "anna", "/start "+code)
	eventually(t, "the reply attempt", func() bool { return len(x.api.messages()) > 0 })
	time.Sleep(50 * time.Millisecond)
	for _, secret := range []string{botToken, "AAH-fake", code} {
		if strings.Contains(x.log.String(), secret) {
			t.Errorf("the log shows %q:\n%s", secret, x.log)
		}
	}
}

func TestTelegramNotConfigured(t *testing.T) {
	e := channelEnv(t)
	if _, err := e.svc.CreateTelegramLink(context.Background(), e.a.ID); !errors.Is(err, notification.ErrTelegramOff) {
		t.Errorf("err = %v, want ErrTelegramOff", err)
	}
	if e.svc.TelegramBot() != "" {
		t.Errorf("bot = %q", e.svc.TelegramBot())
	}
	x := newTG(t)
	if x.svc.TelegramBot() != botName {
		t.Errorf("bot = %q", x.svc.TelegramBot())
	}
}
