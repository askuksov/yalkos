package native_test

import (
	"bytes"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/askuksov/yalkos/internal/auth"
	"github.com/askuksov/yalkos/internal/authn"
	"github.com/askuksov/yalkos/internal/graphql/native"
)

const (
	loginTwoFactor  = `mutation($e: String!, $p: String!) { login(email: $e, password: $p) { user { id } twoFactorChallenge } }`
	verifyTwoFactor = `mutation($c: String!, $code: String!) { verifyTwoFactor(challenge: $c, code: $code) { user { email twoFactorEnabled } recoveryCodesLeft } }`
	startSetup      = `mutation($p: String!) { startTwoFactorSetup(password: $p) { secret otpauthUri } }`
	confirmSetup    = `mutation($code: String!) { confirmTwoFactorSetup(code: $code) }`
	statusQuery     = `{ twoFactorStatus { available enabled required setupRequired recoveryCodesLeft } }`
)

func secretKey(t *testing.T, fill byte) *auth.SecretKey {
	t.Helper()
	k, err := auth.ParseSecretKey([]byte(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{fill}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// twoFactorServer is a server with a secret key and a signed-in owner.
func twoFactorServer(t *testing.T) (server, *client) {
	t.Helper()
	s := newServer(t)
	s.svc.SetSecretKey(secretKey(t, 1))
	return s, ownerBrowser(t, s)
}

// totp is the code of secret for the step ahead of the current one. A code is
// accepted only once: enabling uses ahead 0, the next check ahead 1.
func totp(t *testing.T, secret string, ahead int64) string {
	t.Helper()
	raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatalf("secret %q: %v", secret, err)
	}
	return auth.TOTPCode(raw, auth.TOTPStep(time.Now())+ahead)
}

// enableTwoFactor turns it on for b's user and returns the secret and the
// recovery codes.
func enableTwoFactor(t *testing.T, b *client, password string) (string, []string) {
	t.Helper()
	r := b.do(startSetup, map[string]any{"p": password})
	if len(r.Errors) > 0 {
		t.Fatalf("startTwoFactorSetup: %s", r.raw)
	}
	secret := r.str(t, "startTwoFactorSetup", "secret")
	if !strings.HasPrefix(r.str(t, "startTwoFactorSetup", "otpauthUri"), "otpauth://totp/") {
		t.Fatalf("otpauthUri: %s", r.raw)
	}
	r = b.do(confirmSetup, map[string]any{"code": totp(t, secret, 0)})
	var codes []string
	if err := json.Unmarshal(r.Data["confirmTwoFactorSetup"], &codes); err != nil || len(codes) != 10 {
		t.Fatalf("confirmTwoFactorSetup: %s", r.raw)
	}
	return secret, codes
}

func requireTwoFactor(t *testing.T, owner *client) {
	t.Helper()
	enableTwoFactor(t, owner, "owner-password")
	r := owner.do(`mutation { setTwoFactorRequired(required: true) { required enabled } }`, nil)
	if len(r.Errors) > 0 || !strings.Contains(r.raw, `"required":true`) {
		t.Fatalf("setTwoFactorRequired: %s", r.raw)
	}
}

// onAPIPath sends c's requests to the path the server mounts this API on, the
// only one a gated session reaches.
func onAPIPath(c *client) { c.s.url += authn.GatedPath }

func TestGatedAllowedFieldsExist(t *testing.T) {
	schema := native.NewExecutableSchema(native.Config{}).Schema()
	for _, name := range native.GatedAllowed() {
		if strings.HasPrefix(name, "__") {
			continue
		}
		if schema.Query.Fields.ForName(name) == nil && schema.Mutation.Fields.ForName(name) == nil {
			t.Errorf("%s is not a field of Query or Mutation", name)
		}
	}
}

func TestGatedSessionGraphQL(t *testing.T) {
	s, owner := twoFactorServer(t)
	member := userBrowser(t, s, owner, "MEMBER")
	key := owner.do(`mutation { createApiKey(name: "bot") { key } }`, nil).str(t, "createApiKey", "key")
	requireTwoFactor(t, owner)
	onAPIPath(member)

	allowed := []string{
		`{ viewer { id } }`,
		statusQuery,
		`{ __typename setupStatus { needed } __schema { queryType { name } } __type(name: "User") { name } }`,
		`query { ...F } fragment F on Query { viewer { id } }`,
	}
	for _, q := range allowed {
		if r := member.do(q, nil); len(r.Errors) > 0 {
			t.Errorf("%s: %s", q, r.raw)
		}
	}
	blocked := []string{
		`{ projects { nodes { id } } }`,
		`{ issues { nodes { id } } }`,
		`mutation { createApiKey(name: "x") { key } }`,
		`{ viewer { id } projects { nodes { id } } }`,
		`query { viewer { id } ...F } fragment F on Query { projects { nodes { id } } }`,
		`{ ... on Query { projects { nodes { id } } } }`,
		`query { ...A } fragment A on Query { ...B } fragment B on Query { projects { nodes { id } } }`,
		`mutation { logout createApiKey(name: "x") { key } }`,
		`{ viewer: projects { nodes { id } } }`,
	}
	for _, q := range blocked {
		r := member.do(q, nil)
		if r.code() != "TWO_FACTOR_REQUIRED" || len(r.Data) > 0 {
			t.Errorf("%s: %s", q, r.raw)
		}
	}
	// The operation that operationName selects is the one checked.
	two := member.doNamed(`query Open { viewer { id } } query Closed { projects { nodes { id } } }`, "Closed")
	if two.code() != "TWO_FACTOR_REQUIRED" || len(two.Data) > 0 {
		t.Errorf("selected operation: %s", two.raw)
	}
	// A refused operation runs none of its fields.
	if r := member.do(`{ viewer { id } }`, nil); len(r.Errors) > 0 {
		t.Errorf("session after a blocked logout: %s", r.raw)
	}
	// API keys are never gated.
	if r := s.apiClient(t, key).do(`{ projects { nodes { id } } }`, nil); len(r.Errors) > 0 {
		t.Errorf("API key: %s", r.raw)
	}

	r := member.do(startSetup, map[string]any{"p": "user-password"})
	if len(r.Errors) > 0 {
		t.Fatalf("startTwoFactorSetup: %s", r.raw)
	}
	secret := r.str(t, "startTwoFactorSetup", "secret")
	if r := member.do(confirmSetup, map[string]any{"code": totp(t, secret, 0)}); len(r.Errors) > 0 {
		t.Fatalf("confirmTwoFactorSetup: %s", r.raw)
	}
	// The same session stays signed in and is open again.
	if r := member.do(`{ projects { nodes { id } } }`, nil); len(r.Errors) > 0 {
		t.Errorf("after setup: %s", r.raw)
	}
}

func TestLoginTwoFactorAPI(t *testing.T) {
	s, owner := twoFactorServer(t)
	secret, codes := enableTwoFactor(t, owner, "owner-password")
	creds := map[string]any{"e": "owner@example.com", "p": "owner-password"}

	b := s.browser(t)
	r := b.do(loginTwoFactor, creds)
	if len(r.Errors) > 0 || !strings.Contains(r.raw, `"user":null`) {
		t.Fatalf("login: %s", r.raw)
	}
	challenge := r.str(t, "login", "twoFactorChallenge")
	if challenge == "" {
		t.Fatalf("no challenge: %s", r.raw)
	}
	if c := r.header.Values("Set-Cookie"); len(c) > 0 {
		t.Errorf("login set a cookie: %v", c)
	}

	r = b.do(verifyTwoFactor, map[string]any{"c": challenge, "code": totp(t, secret, 100)})
	if r.code() != "INVALID_INPUT" || r.field() != "code" || strings.Contains(r.raw, challenge) || len(r.header.Values("Set-Cookie")) > 0 {
		t.Errorf("wrong code: %s", r.raw)
	}
	r = b.do(verifyTwoFactor, map[string]any{"c": "bogus", "code": totp(t, secret, 1)})
	if r.code() != "SIGN_IN_EXPIRED" {
		t.Errorf("dead challenge: %s", r.raw)
	}

	r = b.do(verifyTwoFactor, map[string]any{"c": challenge, "code": totp(t, secret, 1)})
	if len(r.Errors) > 0 || r.str(t, "verifyTwoFactor", "user.email") != "owner@example.com" || !strings.Contains(r.raw, `"recoveryCodesLeft":null`) {
		t.Fatalf("verifyTwoFactor: %s", r.raw)
	}
	if len(r.header.Values("Set-Cookie")) == 0 {
		t.Error("verifyTwoFactor set no cookie")
	}
	if r := b.do(`{ viewer { id } }`, nil); len(r.Errors) > 0 {
		t.Errorf("viewer after verify: %s", r.raw)
	}

	rc := s.browser(t)
	challenge = rc.do(loginTwoFactor, creds).str(t, "login", "twoFactorChallenge")
	r = rc.do(verifyTwoFactor, map[string]any{"c": challenge, "code": codes[0]})
	if len(r.Errors) > 0 || !strings.Contains(r.raw, `"recoveryCodesLeft":9`) {
		t.Errorf("recovery code: %s", r.raw)
	}
}

func TestResetPasswordTwoFactorAPI(t *testing.T) {
	s, owner := twoFactorServer(t)
	enableTwoFactor(t, owner, "owner-password")
	m := resetMailer{links: make(chan string, 2)}
	s.svc.SetMailer(m)
	anon := s.browser(t)
	if r := anon.do(requestReset, map[string]any{"e": "owner@example.com"}); len(r.Errors) > 0 {
		t.Fatalf("requestPasswordReset: %s", r.raw)
	}
	s.svc.WaitBackground()
	// The mailer also gets the security emails, which carry no reset link.
	var link string
	for link == "" {
		select {
		case link = <-m.links:
		default:
			t.Fatal("no reset email queued")
		}
	}
	r := anon.do(`mutation($t: String!, $p: String!) { resetPassword(token: $t, password: $p) { user { id } twoFactorChallenge } }`,
		map[string]any{"t": link[strings.LastIndex(link, "/")+1:], "p": "new-owner-password"})
	if len(r.Errors) > 0 || !strings.Contains(r.raw, `"user":null`) || r.str(t, "resetPassword", "twoFactorChallenge") == "" {
		t.Fatalf("resetPassword: %s", r.raw)
	}
	if c := r.header.Values("Set-Cookie"); len(c) > 0 {
		t.Errorf("resetPassword set a cookie: %v", c)
	}
}

func TestTwoFactorSettingsAPI(t *testing.T) {
	s, owner := twoFactorServer(t)
	member := userBrowser(t, s, owner, "MEMBER")

	r := owner.do(`mutation { setTwoFactorRequired(required: true) { required } }`, nil)
	if r.code() != "FORBIDDEN" || !strings.Contains(r.Errors[0].Message, "your own account first") {
		t.Errorf("require without own: %s", r.raw)
	}
	r = owner.do(`mutation { regenerateRecoveryCodes(code: "000000") }`, nil)
	if r.code() != "CONFLICT" {
		t.Errorf("regenerate while off: %s", r.raw)
	}
	secret, _ := enableTwoFactor(t, owner, "owner-password")
	r = owner.do(startSetup, map[string]any{"p": "owner-password"})
	if r.code() != "CONFLICT" {
		t.Errorf("start while on: %s", r.raw)
	}
	r = owner.do(`mutation($code: String!) { regenerateRecoveryCodes(code: $code) }`, map[string]any{"code": totp(t, secret, 1)})
	var codes []string
	if err := json.Unmarshal(r.Data["regenerateRecoveryCodes"], &codes); err != nil || len(codes) != 10 {
		t.Fatalf("regenerate: %s", r.raw)
	}
	r = owner.do(statusQuery, nil)
	want := `{"twoFactorStatus":{"available":true,"enabled":true,"required":false,"setupRequired":false,"recoveryCodesLeft":10}}`
	if !strings.Contains(r.raw, want) {
		t.Errorf("status: %s", r.raw)
	}

	const replace = `mutation($p: String!, $code: String!) { replaceAuthenticator(password: $p, code: $code) { secret otpauthUri } }`
	r = owner.do(replace, map[string]any{"p": "owner-password", "code": codes[0]})
	if len(r.Errors) > 0 || r.str(t, "replaceAuthenticator", "secret") == secret {
		t.Errorf("replaceAuthenticator: %s", r.raw)
	}

	const disable = `mutation($p: String!, $code: String!) { disableTwoFactor(password: $p, code: $code) }`
	if r := owner.do(`mutation { setTwoFactorRequired(required: true) { required } }`, nil); len(r.Errors) > 0 {
		t.Fatalf("require: %s", r.raw)
	}
	r = owner.do(disable, map[string]any{"p": "owner-password", "code": codes[1]})
	onAPIPath(member)
	if r.code() != "FORBIDDEN" || !strings.Contains(r.Errors[0].Message, "required in this workspace") {
		t.Errorf("disable while required: %s", r.raw)
	}
	if r := member.do(`mutation { setTwoFactorRequired(required: false) { required } }`, nil); r.code() != "TWO_FACTOR_REQUIRED" {
		t.Errorf("gated member: %s", r.raw)
	}
	if r := owner.do(`mutation { setTwoFactorRequired(required: false) { required } }`, nil); len(r.Errors) > 0 {
		t.Fatalf("stop requiring: %s", r.raw)
	}
	if r := member.do(`mutation { setTwoFactorRequired(required: true) { required } }`, nil); r.code() != "FORBIDDEN" {
		t.Errorf("member: %s", r.raw)
	}
	r = owner.do(disable, map[string]any{"p": "owner-password", "code": codes[1]})
	if len(r.Errors) > 0 || string(r.Data["disableTwoFactor"]) != "true" {
		t.Errorf("disable: %s", r.raw)
	}
}

// A wrong password is a field error: the client takes an authentication error
// for a lost session.
func TestTwoFactorWrongPasswordAPI(t *testing.T) {
	_, owner := twoFactorServer(t)
	check := func(name, query string, vars map[string]any) {
		t.Helper()
		r := owner.do(query, vars)
		if r.code() != "INVALID_INPUT" || r.field() != "password" || r.Errors[0].Extensions["reason"] != "mismatch" {
			t.Errorf("%s: %s", name, r.raw)
		}
		if r := owner.do(`{ viewer { id } }`, nil); len(r.Errors) > 0 {
			t.Errorf("session after %s: %s", name, r.raw)
		}
	}
	check("startTwoFactorSetup", startSetup, map[string]any{"p": "wrong-password"})
	secret, _ := enableTwoFactor(t, owner, "owner-password")
	vars := map[string]any{"p": "wrong-password", "code": totp(t, secret, 1)}
	check("replaceAuthenticator", `mutation($p: String!, $code: String!) { replaceAuthenticator(password: $p, code: $code) { secret } }`, vars)
	check("disableTwoFactor", `mutation($p: String!, $code: String!) { disableTwoFactor(password: $p, code: $code) }`, vars)
}

// A server without the right key says nothing about it to the user.
func TestTwoFactorKeyErrorsAPI(t *testing.T) {
	s := newServer(t)
	owner := ownerBrowser(t, s)
	r := owner.do(startSetup, map[string]any{"p": "owner-password"})
	if r.code() != "TWO_FACTOR_UNAVAILABLE" || strings.Contains(r.raw, "SECRET_KEY") {
		t.Errorf("without a key: %s", r.raw)
	}

	s.svc.SetSecretKey(secretKey(t, 1))
	secret, _ := enableTwoFactor(t, owner, "owner-password")
	b := s.browser(t)
	challenge := b.do(loginTwoFactor, map[string]any{"e": "owner@example.com", "p": "owner-password"}).str(t, "login", "twoFactorChallenge")
	s.svc.SetSecretKey(secretKey(t, 2))
	r = b.do(verifyTwoFactor, map[string]any{"c": challenge, "code": totp(t, secret, 1)})
	if r.code() != "INTERNAL_ERROR" || r.Errors[0].Message != "Internal error" || strings.Contains(r.raw, challenge) {
		t.Errorf("wrong key: %s", r.raw)
	}
}

func TestTwoFactorEnabledVisibility(t *testing.T) {
	s, owner := twoFactorServer(t)
	enableTwoFactor(t, owner, "owner-password")
	member := userBrowser(t, s, owner, "MEMBER")
	admin := userBrowser(t, s, owner, "ADMIN")

	seen := func(b *client) map[string]*bool {
		t.Helper()
		r := b.do(`{ viewer { id } members { id role twoFactorEnabled } }`, nil)
		var viewer struct{ ID string }
		var members []struct {
			ID, Role         string
			TwoFactorEnabled *bool
		}
		if len(r.Errors) > 0 || json.Unmarshal(r.Data["viewer"], &viewer) != nil || json.Unmarshal(r.Data["members"], &members) != nil {
			t.Fatalf("members: %s", r.raw)
		}
		out := map[string]*bool{}
		for _, m := range members {
			k := m.Role
			if m.ID == viewer.ID {
				k = "self"
			}
			out[k] = m.TwoFactorEnabled
		}
		return out
	}

	m := seen(member)
	if m["self"] == nil || *m["self"] || m["OWNER"] != nil || m["ADMIN"] != nil {
		t.Errorf("member sees %v", m)
	}
	for name, b := range map[string]*client{"admin": admin, "owner": owner} {
		got := seen(b)
		for who, v := range got {
			want := who == "OWNER" || (who == "self" && name == "owner")
			if v == nil || *v != want {
				t.Errorf("%s sees %s = %v, want %v", name, who, v, want)
			}
		}
	}
}

func TestTwoFactorMutationsRefuseAPIKey(t *testing.T) {
	s, owner := twoFactorServer(t)
	key := owner.do(`mutation { createApiKey(name: "bot") { key } }`, nil).str(t, "createApiKey", "key")
	api := s.apiClient(t, key)
	for name, q := range map[string]string{
		"startTwoFactorSetup":     `mutation { startTwoFactorSetup(password: "owner-password") { secret } }`,
		"replaceAuthenticator":    `mutation { replaceAuthenticator(password: "owner-password", code: "000000") { secret } }`,
		"confirmTwoFactorSetup":   `mutation { confirmTwoFactorSetup(code: "000000") }`,
		"regenerateRecoveryCodes": `mutation { regenerateRecoveryCodes(code: "000000") }`,
		"disableTwoFactor":        `mutation { disableTwoFactor(password: "owner-password", code: "000000") }`,
		"setTwoFactorRequired":    `mutation { setTwoFactorRequired(required: true) { required } }`,
	} {
		if r := api.do(q, nil); r.code() != "FORBIDDEN" || !strings.Contains(r.Errors[0].Message, "signed-in session") {
			t.Errorf("%s with API key: %s", name, r.raw)
		}
	}
}
