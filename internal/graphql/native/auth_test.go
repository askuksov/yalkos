package native_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/textproto"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/askuksov/yalkos/db"
	"github.com/askuksov/yalkos/internal/authn"
	"github.com/askuksov/yalkos/internal/blob"
	"github.com/askuksov/yalkos/internal/config"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/attachment"
	"github.com/askuksov/yalkos/internal/domain/audit"
	"github.com/askuksov/yalkos/internal/domain/comment"
	"github.com/askuksov/yalkos/internal/domain/email"
	"github.com/askuksov/yalkos/internal/domain/gitlink"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/label"
	"github.com/askuksov/yalkos/internal/domain/milestone"
	"github.com/askuksov/yalkos/internal/domain/notification"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/domain/timeline"
	"github.com/askuksov/yalkos/internal/domain/webhook"
	"github.com/askuksov/yalkos/internal/graphql/native"
	"github.com/askuksov/yalkos/internal/mail"
	"github.com/askuksov/yalkos/internal/notify/channel"
	"github.com/askuksov/yalkos/internal/store"
	"github.com/askuksov/yalkos/internal/store/q"
	"github.com/askuksov/yalkos/internal/testdb"
	"github.com/askuksov/yalkos/internal/webhook/delivery"
	"github.com/askuksov/yalkos/internal/webhook/linearpayload"
)

var quiet = slog.New(slog.NewJSONHandler(io.Discard, nil))

type server struct {
	url  string
	svc  *account.Service
	pool *pgxpool.Pool
	deps native.Deps
}

func newServer(t *testing.T) server {
	t.Helper()
	return newServerTrusting(t)
}

// newServerTrusting is newServer with the given trusted proxy ranges.
func newServerTrusting(t *testing.T, trusted ...netip.Prefix) server {
	t.Helper()
	return newServerWith(t, nil, trusted...)
}

// newServerWith is newServerTrusting with a hook that adjusts the services
// before the handler is built.
func newServerWith(t *testing.T, adjust func(*native.Deps), trusted ...netip.Prefix) server {
	t.Helper()
	ctx := context.Background()
	_, pool := testdb.New(t)
	if err := store.Migrate(ctx, pool, db.Migrations()); err != nil {
		t.Fatal(err)
	}
	base, _ := url.Parse("http://yalkos.test")
	svc := account.New(pool, time.Now, base.String())
	if err := svc.RefreshSetupCode(ctx); err != nil {
		t.Fatal(err)
	}
	deps := testDeps(t, pool, svc)
	if adjust != nil {
		adjust(&deps)
	}
	srv := httptest.NewServer(authn.Middleware(svc, base, quiet, trusted...)(native.NewHandler(deps)))
	t.Cleanup(srv.Close)
	return server{url: srv.URL, svc: svc, pool: pool, deps: deps}
}

// testDeps builds the native API services over pool (files in a temp dir).
func testDeps(t *testing.T, pool *pgxpool.Pool, accounts *account.Service) native.Deps {
	t.Helper()
	projects := project.New(pool, time.Now)
	issues := issue.New(pool, projects, time.Now)
	files, err := blob.NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	attachments := attachment.New(pool, issues, files, &blob.Locks{}, 25<<20, time.Now)
	issues.SetLinker(attachments)
	// Test receivers listen on loopback, so private networks are allowed.
	webhooks := webhook.New(pool, webhook.Options{
		AllowPrivate: true, BaseURL: "http://yalkos.test", Builder: linearpayload.New("http://yalkos.test"),
	})
	webhooks.SetSender(delivery.NewSender(delivery.SenderOptions{AllowPrivate: true}))
	return native.Deps{
		Accounts: accounts, Projects: projects, Issues: issues, Audit: audit.New(pool),
		Milestones: milestone.New(pool, projects, time.Now), Labels: label.New(pool, time.Now),
		Comments: comment.New(pool, issues, attachments, time.Now), Attachments: attachments,
		Timeline: timeline.New(pool), Webhooks: webhooks, Git: gitlink.New(pool, gitlink.Options{BaseURL: "http://yalkos.test"}),
		Notifications: notification.New(pool, notification.Options{
			Now: time.Now, AllowPrivate: true, BaseURL: "http://yalkos.test",
			Channels: channel.NewSender(channel.Options{AllowPrivate: true}),
		}),
		Email:   email.New(pool, email.Options{BaseURL: "http://yalkos.test", Logger: quiet}),
		BaseURL: &url.URL{Scheme: "http", Host: "yalkos.test"}, Logger: quiet,
	}
}

type gqlErr struct {
	Message    string         `json:"message"`
	Extensions map[string]any `json:"extensions"`
}

type result struct {
	Data   map[string]json.RawMessage `json:"data"`
	Errors []gqlErr                   `json:"errors"`
	raw    string
	header http.Header
}

// client is a browser-like client (cookie jar) or an API client (fixed Authorization).
type client struct {
	t    *testing.T
	s    server
	http *http.Client
	auth string
	// forwardedFor, when set, is sent as X-Forwarded-For.
	forwardedFor string
}

func (s server) browser(t *testing.T) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: t, s: s, http: &http.Client{Jar: jar}}
}

func (s server) apiClient(t *testing.T, key string) *client {
	return &client{t: t, s: s, http: &http.Client{}, auth: key}
}

func (c *client) do(query string, vars map[string]any) result {
	c.t.Helper()
	return c.send(map[string]any{"query": query, "variables": vars})
}

// doNamed runs the operation called name of a document with several.
func (c *client) doNamed(query, name string) result {
	c.t.Helper()
	return c.send(map[string]any{"query": query, "operationName": name})
}

func (c *client) send(request map[string]any) result {
	c.t.Helper()
	body, _ := json.Marshal(request)
	req, _ := http.NewRequest("POST", c.s.url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if c.auth != "" {
		req.Header.Set("Authorization", c.auth)
	}
	if c.forwardedFor != "" {
		req.Header.Set("X-Forwarded-For", c.forwardedFor)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var r result
	if err := json.Unmarshal(raw, &r); err != nil {
		c.t.Fatalf("decode %s: %v", raw, err)
	}
	r.raw = string(raw)
	r.header = resp.Header
	return r
}

func (r result) code() string {
	if len(r.Errors) == 0 {
		return ""
	}
	s, _ := r.Errors[0].Extensions["code"].(string)
	return s
}

func (r result) field() string {
	if len(r.Errors) == 0 {
		return ""
	}
	s, _ := r.Errors[0].Extensions["field"].(string)
	return s
}

func (r result) str(t *testing.T, key, path string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Data[key], &m); err != nil {
		t.Fatalf("data.%s: %v (%s)", key, err, r.raw)
	}
	var cur any = m
	for _, p := range strings.Split(path, ".") {
		cur = cur.(map[string]any)[p]
	}
	s, _ := cur.(string)
	return s
}

const setupMutation = `mutation($in: SetupInput!) { setup(input: $in) { id role } }`

func setupVars(code string) map[string]any {
	return map[string]any{"in": map[string]any{
		"code": code, "workspaceName": "Acme", "name": "Olga", "email": "owner@example.com", "password": "owner-password",
	}}
}

func ownerBrowser(t *testing.T, s server) *client {
	t.Helper()
	b := s.browser(t)
	if r := b.do(setupMutation, setupVars(s.svc.SetupCode())); len(r.Errors) > 0 {
		t.Fatalf("setup: %s", r.raw)
	}
	return b
}

func TestSetupLoginViewerFlow(t *testing.T) {
	s := newServer(t)
	b := s.browser(t)

	if r := b.do(`{ setupStatus { needed } }`, nil); !strings.Contains(r.raw, `"needed":true`) {
		t.Fatalf("setupStatus: %s", r.raw)
	}
	if r := b.do(setupMutation, setupVars(s.svc.SetupCode())); r.str(t, "setup", "role") != "OWNER" {
		t.Fatalf("setup: %s", r.raw)
	}
	if r := b.do(`{ viewer { role email } }`, nil); r.str(t, "viewer", "role") != "OWNER" {
		t.Fatalf("viewer after setup: %s", r.raw)
	}
	if r := b.do(`mutation { logout }`, nil); len(r.Errors) > 0 {
		t.Fatalf("logout: %s", r.raw)
	}
	if r := b.do(`{ viewer { id } }`, nil); r.code() != "AUTHENTICATION_ERROR" {
		t.Fatalf("viewer after logout: %s", r.raw)
	}
	r := b.do(`mutation($e: String!, $p: String!) { login(email: $e, password: $p) { user { name } } }`,
		map[string]any{"e": "owner@example.com", "p": "owner-password"})
	if r.str(t, "login", "user.name") != "Olga" {
		t.Fatalf("login: %s", r.raw)
	}
	if r := b.do(`{ viewer { name } }`, nil); r.str(t, "viewer", "name") != "Olga" {
		t.Fatalf("viewer after login: %s", r.raw)
	}
}

func TestLoginLimitBehindTrustedProxy(t *testing.T) {
	const login = `mutation($e: String!, $p: String!) { login(email: $e, password: $p) { user { name } } }`
	attempt := func(b *client, ip, password string) result {
		b.forwardedFor = ip
		return b.do(login, map[string]any{"e": "owner@example.com", "p": password})
	}
	// Ten failures from one client address, then a correct login from another.
	run := func(t *testing.T, s server) result {
		b := ownerBrowser(t, s)
		for i := 0; i < 10; i++ {
			if r := attempt(b, "203.0.113.1", "wrong-password"); r.code() != "AUTHENTICATION_ERROR" {
				t.Fatalf("failure %d: %s", i+1, r.raw)
			}
		}
		return attempt(b, "203.0.113.2", "owner-password")
	}

	t.Run("trusted proxy", func(t *testing.T) {
		s := newServerTrusting(t, netip.MustParsePrefix("127.0.0.0/8"))
		if r := run(t, s); r.str(t, "login", "user.name") != "Olga" {
			t.Fatalf("login from a second client address: %s", r.raw)
		}
	})
	t.Run("no trusted proxy", func(t *testing.T) {
		s := newServer(t)
		if r := run(t, s); r.code() != "RATE_LIMITED" {
			t.Fatalf("login with a spoofed header: %s", r.raw)
		}
	})
}

func TestSetupWrongCode(t *testing.T) {
	s := newServer(t)
	r := s.browser(t).do(setupMutation, setupVars("WRONGCOD"))
	if r.code() != "INVALID_INPUT" || r.field() != "code" {
		t.Fatalf("got %s", r.raw)
	}
}

func TestInviteAcceptFlow(t *testing.T) {
	s := newServer(t)
	owner := ownerBrowser(t, s)
	r := owner.do(`mutation { createInvite(role: MEMBER) { url invite { role } } }`, nil)
	inviteURL := r.str(t, "createInvite", "url")
	token := inviteURL[strings.LastIndex(inviteURL, "/")+1:]
	if !strings.HasPrefix(inviteURL, "http://yalkos.test/invite/") || token == "" {
		t.Fatalf("createInvite: %s", r.raw)
	}

	m := s.browser(t)
	r = m.do(`mutation($in: AcceptInviteInput!) { acceptInvite(input: $in) { role } }`, map[string]any{"in": map[string]any{
		"token": token, "name": "Mia", "email": "mia@example.com", "password": "mia-password",
	}})
	if r.str(t, "acceptInvite", "role") != "MEMBER" {
		t.Fatalf("acceptInvite: %s", r.raw)
	}
	if r := m.do(`{ viewer { role } }`, nil); r.str(t, "viewer", "role") != "MEMBER" {
		t.Fatalf("viewer: %s", r.raw)
	}
	if r := m.do(`mutation { createInvite(role: MEMBER) { url } }`, nil); r.code() != "FORBIDDEN" {
		t.Errorf("member createInvite: %s", r.raw)
	}
	if r := owner.do(`{ members { email role } }`, nil); !strings.Contains(r.raw, "mia@example.com") {
		t.Errorf("members: %s", r.raw)
	}
}

// queueMailer is a mailer that is on and accepts every message.
type queueMailer struct{}

func (queueMailer) Enabled() bool { return true }

func (queueMailer) Queue(context.Context, pgx.Tx, *q.Queries, email.Outgoing) (bool, error) {
	return true, nil
}

func TestCreateInviteEmailField(t *testing.T) {
	s := newServer(t)
	owner := ownerBrowser(t, s)
	const create = `mutation($e: String) { createInvite(role: MEMBER, email: $e) { emailQueued url invite { email emailStatus } } }`

	r := owner.do(create, map[string]any{"e": "new@example.com"})
	if len(r.Errors) > 0 || !strings.Contains(r.raw, `"emailQueued":false`) || r.str(t, "createInvite", "invite.email") != "new@example.com" {
		t.Fatalf("createInvite without SMTP: %s", r.raw)
	}
	if r := owner.do(`{ invites { email emailStatus emailError } }`, nil); !strings.Contains(r.raw, `"email":"new@example.com","emailStatus":null,"emailError":null`) {
		t.Errorf("invites: %s", r.raw)
	}
	if r := owner.do(create, map[string]any{"e": "nope"}); r.code() != "INVALID_INPUT" || r.field() != "email" {
		t.Errorf("invalid email: %s", r.raw)
	}
	if r := owner.do(`mutation { createInvite(role: MEMBER) { emailQueued invite { email } } }`, nil); !strings.Contains(r.raw, `"emailQueued":false,"invite":{"email":null}`) {
		t.Errorf("createInvite without email: %s", r.raw)
	}

	s.svc.SetMailer(queueMailer{})
	if r := owner.do(create, map[string]any{"e": "other@example.com"}); !strings.Contains(r.raw, `"emailQueued":true`) {
		t.Errorf("createInvite with SMTP: %s", r.raw)
	}
}

// The accept page reads the invite before anyone signs in.
func TestInviteQueryPublic(t *testing.T) {
	s := newServer(t)
	owner := ownerBrowser(t, s)
	r := owner.do(`mutation { createInvite(role: ADMIN, email: "new@example.com") { url } }`, nil)
	inviteURL := r.str(t, "createInvite", "url")
	token := inviteURL[strings.LastIndex(inviteURL, "/")+1:]

	const query = `query($t: String!) { invite(token: $t) { email role expiresAt } }`
	anon := s.browser(t)
	r = anon.do(query, map[string]any{"t": token})
	if len(r.Errors) > 0 || r.str(t, "invite", "email") != "new@example.com" || r.str(t, "invite", "role") != "ADMIN" || r.str(t, "invite", "expiresAt") == "" {
		t.Fatalf("invite: %s", r.raw)
	}
	r = anon.do(query, map[string]any{"t": "bogus"})
	if len(r.Errors) > 0 || string(r.Data["invite"]) != "null" {
		t.Errorf("bogus token: %s", r.raw)
	}
}

func TestSetupStatusEmailEnabled(t *testing.T) {
	s := newServer(t)
	anon := s.browser(t)
	if r := anon.do(`{ setupStatus { emailEnabled } }`, nil); !strings.Contains(r.raw, `"emailEnabled":false`) {
		t.Fatalf("without a mailer: %s", r.raw)
	}
	s.svc.SetMailer(queueMailer{})
	if r := anon.do(`{ setupStatus { emailEnabled } }`, nil); !strings.Contains(r.raw, `"emailEnabled":true`) {
		t.Fatalf("with a mailer: %s", r.raw)
	}
}

// resetMailer is a mailer that is on and keeps the reset links it is given.
type resetMailer struct{ links chan string }

func (resetMailer) Enabled() bool { return true }

func (m resetMailer) Queue(_ context.Context, _ pgx.Tx, _ *q.Queries, o email.Outgoing) (bool, error) {
	m.links <- resetLinkIn.FindString(o.Message.Text)
	return true, nil
}

var resetLinkIn = regexp.MustCompile(`http://yalkos\.test/reset-password/[A-Za-z0-9_-]+`)

const requestReset = `mutation($e: String!) { requestPasswordReset(email: $e) }`

func TestResetPasswordSetsCookie(t *testing.T) {
	s := newServer(t)
	owner := ownerBrowser(t, s)
	m := resetMailer{links: make(chan string, 1)}
	s.svc.SetMailer(m)

	anon := s.browser(t)
	if r := anon.do(requestReset, map[string]any{"e": "owner@example.com"}); len(r.Errors) > 0 || string(r.Data["requestPasswordReset"]) != "true" {
		t.Fatalf("requestPasswordReset: %s", r.raw)
	}
	s.svc.WaitBackground()
	var link string
	select {
	case link = <-m.links:
	default:
		t.Fatal("no reset email queued")
	}
	token := link[strings.LastIndex(link, "/")+1:]

	const valid = `query($t: String!) { passwordReset(token: $t) }`
	if r := anon.do(valid, map[string]any{"t": token}); string(r.Data["passwordReset"]) != "true" {
		t.Fatalf("passwordReset: %s", r.raw)
	}
	if r := anon.do(valid, map[string]any{"t": "bogus"}); len(r.Errors) > 0 || string(r.Data["passwordReset"]) != "false" {
		t.Fatalf("passwordReset of a bogus token: %s", r.raw)
	}
	const reset = `mutation($t: String!, $p: String!) { resetPassword(token: $t, password: $p) { user { email } } }`
	if r := anon.do(reset, map[string]any{"t": token, "p": "new-owner-password"}); r.str(t, "resetPassword", "user.email") != "owner@example.com" {
		t.Fatalf("resetPassword: %s", r.raw)
	}
	if r := anon.do(`{ viewer { email } }`, nil); r.str(t, "viewer", "email") != "owner@example.com" {
		t.Fatalf("viewer after reset: %s", r.raw)
	}
	if r := owner.do(`{ viewer { email } }`, nil); r.code() != "AUTHENTICATION_ERROR" {
		t.Errorf("session from before the reset: %s", r.raw)
	}
	r := s.browser(t).do(reset, map[string]any{"t": token, "p": "other-password"})
	if r.code() != "RESET_LINK_INVALID" || r.Errors[0].Message != "This password reset link is invalid or has expired." {
		t.Errorf("second use: %s", r.raw)
	}
}

func TestRequestPasswordResetUnknownEmail(t *testing.T) {
	s := newServer(t)
	ownerBrowser(t, s)
	anon := s.browser(t)
	r := anon.do(requestReset, map[string]any{"e": "nobody@example.com"})
	if r.code() != "EMAIL_NOT_CONFIGURED" || r.Errors[0].Message != "Email is not configured on this server." {
		t.Errorf("without a mailer: %s", r.raw)
	}

	m := resetMailer{links: make(chan string, 1)}
	s.svc.SetMailer(m)
	if r := anon.do(requestReset, map[string]any{"e": "nobody@example.com"}); len(r.Errors) > 0 || string(r.Data["requestPasswordReset"]) != "true" {
		t.Fatalf("unknown email: %s", r.raw)
	}
	s.svc.WaitBackground()
	if len(m.links) != 0 {
		t.Error("an email was queued for an unknown address")
	}
	if r := anon.do(requestReset, map[string]any{"e": "nope"}); r.code() != "INVALID_INPUT" || r.field() != "email" {
		t.Errorf("invalid email: %s", r.raw)
	}
}

func TestApiKeyFlow(t *testing.T) {
	s := newServer(t)
	owner := ownerBrowser(t, s)
	r := owner.do(`mutation { createApiKey(name: "CI") { key apiKey { id displayPrefix } } }`, nil)
	key := r.str(t, "createApiKey", "key")
	id := r.str(t, "createApiKey", "apiKey.id")
	if !strings.HasPrefix(key, "yal_api_") {
		t.Fatalf("createApiKey: %s", r.raw)
	}
	api := s.apiClient(t, key)
	if r := api.do(`{ viewer { role } }`, nil); r.str(t, "viewer", "role") != "OWNER" {
		t.Fatalf("viewer with key: %s", r.raw)
	}
	if r := owner.do(`mutation($id: ID!) { revokeApiKey(id: $id) }`, map[string]any{"id": id}); len(r.Errors) > 0 {
		t.Fatalf("revoke: %s", r.raw)
	}
	if r := api.do(`{ viewer { role } }`, nil); r.code() != "AUTHENTICATION_ERROR" {
		t.Fatalf("viewer with revoked key: %s", r.raw)
	}
}

func TestValidationError(t *testing.T) {
	s := newServer(t)
	ownerBrowser(t, s)
	r := s.browser(t).do(`mutation { login(email: "", password: "x") { user { id } } }`, nil)
	if r.code() != "INVALID_INPUT" || r.field() != "email" {
		t.Fatalf("got %s", r.raw)
	}
	r = s.browser(t).do(`mutation { login(email: "owner@example.com", password: "nope-nope") { user { id } } }`, nil)
	if r.code() != "AUTHENTICATION_ERROR" || r.Errors[0].Message != "Invalid email or password" {
		t.Fatalf("wrong password: %s", r.raw)
	}
}

func TestInternalErrorHidden(t *testing.T) {
	s := newServer(t)
	b := ownerBrowser(t, s)
	s.pool.Close()
	r := b.do(`mutation { login(email: "owner@example.com", password: "owner-password") { user { id } } }`, nil)
	if r.code() != "INTERNAL_ERROR" || r.Errors[0].Message != "Internal error" {
		t.Fatalf("got %s", r.raw)
	}
	if strings.Contains(strings.ToLower(r.raw), "pool") || strings.Contains(strings.ToLower(r.raw), "sql") {
		t.Errorf("internal details leaked: %s", r.raw)
	}
}

// Credential mutations are expensive in the cost model, so one request cannot
// batch many password guesses.
func TestComplexityLimit(t *testing.T) {
	s := newServer(t)
	var sb strings.Builder
	sb.WriteString("mutation {")
	for i := range 25 {
		fmt.Fprintf(&sb, ` a%d: login(email: "owner@example.com", password: "guess-%d") { user { id } }`, i, i)
	}
	sb.WriteString(" }")
	r := s.browser(t).do(sb.String(), nil)
	if r.code() != "COMPLEXITY_LIMIT_EXCEEDED" {
		t.Fatalf("got %s", r.raw[:min(len(r.raw), 300)])
	}
}

// API keys cannot manage credentials: a leaked key must not mint new keys,
// change the password or invite people.
func TestCredentialManagementNeedsSession(t *testing.T) {
	s := newServer(t)
	owner := ownerBrowser(t, s)
	r := owner.do(`mutation { createApiKey(name: "bot") { key apiKey { id } } }`, nil)
	api := s.apiClient(t, r.str(t, "createApiKey", "key"))
	keyID := r.str(t, "createApiKey", "apiKey.id")
	inviteID := owner.do(`mutation { createInvite(role: MEMBER) { invite { id } } }`, nil).str(t, "createInvite", "invite.id")

	cases := map[string]struct {
		q    string
		vars map[string]any
	}{
		"createApiKey":   {`mutation { createApiKey(name: "more") { key } }`, nil},
		"revokeApiKey":   {`mutation($id: ID!) { revokeApiKey(id: $id) }`, map[string]any{"id": keyID}},
		"changePassword": {`mutation { changePassword(current: "owner-password", next: "other-password") }`, nil},
		"createInvite":   {`mutation { createInvite(role: MEMBER) { url } }`, nil},
		"revokeInvite":   {`mutation($id: ID!) { revokeInvite(id: $id) }`, map[string]any{"id": inviteID}},
	}
	for name, c := range cases {
		res := api.do(c.q, c.vars)
		if res.code() != "FORBIDDEN" || !strings.Contains(res.Errors[0].Message, "signed-in session") {
			t.Errorf("%s with API key: %s", name, res.raw)
		}
	}
	if res := api.do(`{ viewer { role } }`, nil); res.str(t, "viewer", "role") != "OWNER" {
		t.Errorf("viewer with API key: %s", res.raw)
	}
}

// Cheap root fields cannot be batched by the thousand either: the number of
// root fields per operation is capped separately from the cost budget.
func TestRootFieldLimit(t *testing.T) {
	s := newServer(t)
	var sb strings.Builder
	sb.WriteString("{")
	for i := range 100 {
		fmt.Fprintf(&sb, " a%d: setupStatus { needed }", i)
	}
	sb.WriteString(" }")
	r := s.browser(t).do(sb.String(), nil)
	if r.code() != "COMPLEXITY_LIMIT_EXCEEDED" {
		t.Fatalf("100 root fields: %s", r.raw[:min(len(r.raw), 300)])
	}
	// Fragments count too.
	r = s.browser(t).do(`query { ...F } fragment F on Query { `+strings.Repeat("setupStatus { needed } ", 1)+strings.TrimPrefix(sb.String(), "{"), nil)
	if r.code() != "COMPLEXITY_LIMIT_EXCEEDED" {
		t.Fatalf("root fields via fragment: %s", r.raw[:min(len(r.raw), 300)])
	}
	if r := s.browser(t).do(`{ a: setupStatus { needed } b: setupStatus { needed } }`, nil); len(r.Errors) > 0 {
		t.Fatalf("2 root fields: %s", r.raw)
	}
}

// failingSender is an SMTP server that refuses the login.
type failingSender struct{}

func (failingSender) Send(context.Context, mail.Message) error {
	return fmt.Errorf("smtp auth: %w", &textproto.Error{Code: 535, Msg: "5.7.8 Authentication failed"})
}

// mailOn turns email on in the API with sender and a full configuration.
func mailOn(sender mail.Sender) func(*native.Deps) {
	return func(d *native.Deps) {
		d.Email = email.New(nil, email.Options{
			Sender: sender, BaseURL: "http://localhost:8080", Logger: quiet,
			SMTP: config.SMTP{
				Host: "smtp.example.com", Port: 587, TLS: config.SMTPStartTLS,
				Username: "yalkos", Password: "smtp-password-123", From: "yalkos@example.com",
			},
		})
	}
}

const emailSettingsQuery = `{ emailSettings { enabled host port tls usernameSet from baseUrl baseUrlIsLocal } }`

func TestEmailSettingsForbiddenForMember(t *testing.T) {
	s := newServerWith(t, mailOn(failingSender{}))
	owner := ownerBrowser(t, s)
	member := userBrowser(t, s, owner, "MEMBER")
	if r := member.do(emailSettingsQuery, nil); r.code() != "FORBIDDEN" {
		t.Errorf("member emailSettings: %s", r.raw)
	}
	if r := member.do(`mutation { sendTestEmail { ok } }`, nil); r.code() != "FORBIDDEN" {
		t.Errorf("member sendTestEmail: %s", r.raw)
	}

	admin := userBrowser(t, s, owner, "ADMIN")
	r := admin.do(emailSettingsQuery, nil)
	want := `{"emailSettings":{"enabled":true,"host":"smtp.example.com","port":587,"tls":"STARTTLS","usernameSet":true,` +
		`"from":"yalkos@example.com","baseUrl":"http://localhost:8080","baseUrlIsLocal":true}}`
	if len(r.Errors) > 0 || string(mustJSON(t, r.Data)) != want {
		t.Errorf("admin emailSettings: %s", r.raw)
	}
	if strings.Contains(r.raw, "smtp-password-123") {
		t.Errorf("emailSettings shows the password: %s", r.raw)
	}

	// API keys carry their user's role: an admin's key may, a member's may not.
	apiKey := func(b *client) *client {
		r := b.do(`mutation { createApiKey(name: "bot") { key } }`, nil)
		return s.apiClient(t, r.str(t, "createApiKey", "key"))
	}
	adminKey, memberKey := apiKey(admin), apiKey(member)
	if r := adminKey.do(emailSettingsQuery, nil); len(r.Errors) > 0 || string(mustJSON(t, r.Data)) != want {
		t.Errorf("admin key emailSettings: %s", r.raw)
	}
	r = adminKey.do(`mutation { sendTestEmail { ok sentTo error } }`, nil)
	if len(r.Errors) > 0 || !strings.Contains(r.raw, `"ok":false`) || !strings.HasPrefix(r.str(t, "sendTestEmail", "sentTo"), "user") {
		t.Errorf("admin key sendTestEmail: %s", r.raw)
	}
	if r := memberKey.do(emailSettingsQuery, nil); r.code() != "FORBIDDEN" {
		t.Errorf("member key emailSettings: %s", r.raw)
	}
	if r := memberKey.do(`mutation { sendTestEmail { ok } }`, nil); r.code() != "FORBIDDEN" {
		t.Errorf("member key sendTestEmail: %s", r.raw)
	}
}

func TestSendTestEmailResult(t *testing.T) {
	s := newServerWith(t, mailOn(failingSender{}))
	owner := ownerBrowser(t, s)
	r := owner.do(`mutation { sendTestEmail { ok sentTo error } }`, nil)
	want := `{"sendTestEmail":{"ok":false,"sentTo":"owner@example.com","error":"smtp auth: 535 5.7.8 Authentication failed"}}`
	if len(r.Errors) > 0 || string(mustJSON(t, r.Data)) != want {
		t.Fatalf("sendTestEmail: %s", r.raw)
	}

	ok := newServerWith(t, mailOn(&recordingSender{}))
	r = ownerBrowser(t, ok).do(`mutation { sendTestEmail { ok sentTo error } }`, nil)
	if want := `{"sendTestEmail":{"ok":true,"sentTo":"owner@example.com","error":null}}`; string(mustJSON(t, r.Data)) != want {
		t.Fatalf("sendTestEmail that went out: %s", r.raw)
	}

	off := newServer(t)
	offOwner := ownerBrowser(t, off)
	if r := offOwner.do(`mutation { sendTestEmail { ok } }`, nil); r.code() != "EMAIL_NOT_CONFIGURED" {
		t.Errorf("sendTestEmail with email off: %s", r.raw)
	}
	r = offOwner.do(emailSettingsQuery, nil)
	want = `{"emailSettings":{"enabled":false,"host":null,"port":null,"tls":null,"usernameSet":false,` +
		`"from":null,"baseUrl":"http://yalkos.test","baseUrlIsLocal":false}}`
	if string(mustJSON(t, r.Data)) != want {
		t.Errorf("emailSettings with email off: %s", r.raw)
	}

	// The sixth test email in ten minutes is refused.
	for range 4 {
		owner.do(`mutation { sendTestEmail { ok } }`, nil)
	}
	if r := owner.do(`mutation { sendTestEmail { ok } }`, nil); r.code() != "RATE_LIMITED" {
		t.Errorf("sixth sendTestEmail: %s", r.raw)
	}
}

// recordingSender accepts every message.
type recordingSender struct{}

func (*recordingSender) Send(context.Context, mail.Message) error { return nil }

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
