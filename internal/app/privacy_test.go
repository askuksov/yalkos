package app_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/askuksov/yalkos/db"
	"github.com/askuksov/yalkos/internal/authn"
	"github.com/askuksov/yalkos/internal/config"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/store"
	"github.com/askuksov/yalkos/internal/testdb"
)

// The leak matrix: the real server over a workspace with a private project
// P (key ZEPHYR, formerly ZEPHOLD) and a workspace project W (key WRK). Every
// surface is read and written as an outsider O, a member M of P and an Admin
// who is not a member of P. O must get exactly what a missing object gets
// and nothing of P anywhere in any answer; M and the Admin get P.
//
// Everything of P carries "Zephyr" (names, titles, bodies, files) or
// "zephyr" (the git branch), so the scan finds it in any answer, next to P's
// ids. The issue moved from P to W is called "Relocated task": it is W's now.

// pUser is one person of the fixture with a session and an API key.
type pUser struct {
	name, id, token, key string
}

type privacyFix struct {
	addr string
	pool *pgxpool.Pool

	owner, admin, m, o pUser

	// P, the private project, and what it holds.
	pID, pState, pMilestone, pIssue, pSub, pComment, pSubComment, pAttachment, pWebhook, pGitItem string
	pStates                                                                                       []string
	// W, the workspace project, and what it holds; wMoved came from P,
	// where it was movedFormer.
	wID, wIssue, wMoved, wMovedIdent, wMilestone, wComment, wAttachment, wState string
	movedFormer                                                                 string
	labelID, gitConn                                                            string

	hooks *hookRecorder
	// secrets are the strings of P an outsider must never get.
	secrets []string

	mu   sync.Mutex
	mcps map[string]*mcp.ClientSession
}

const (
	pAttachmentName = "Zephyr-notes.txt"
	wAttachmentName = "open-notes.txt"
	pBranch         = "zephyr-1-draft"
	wBranch         = "wrk-1-open"
)

// hookRecorder keeps the webhook requests by path.
type hookRecorder struct {
	mu     sync.Mutex
	bodies map[string][]string
}

func (h *hookRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	h.mu.Lock()
	h.bodies[r.URL.Path] = append(h.bodies[r.URL.Path], string(b))
	h.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

func (h *hookRecorder) got(path string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.bodies[path])
}

func newPrivacyFix(t *testing.T) *privacyFix {
	t.Helper()
	url, pool := testdb.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := store.Migrate(ctx, pool, db.Migrations()); err != nil {
		t.Fatal(err)
	}
	accounts := account.New(pool, time.Now, "http://localhost:8080")
	if err := accounts.RefreshSetupCode(ctx); err != nil {
		t.Fatal(err)
	}
	owner, ownerToken, err := accounts.Setup(ctx, account.SetupInput{Code: accounts.SetupCode(), WorkspaceName: "W", Name: "Olga Owner",
		Email: "owner@example.com", Password: "owner-password"}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	withKey := func(u account.User, token string) pUser {
		_, key, err := accounts.CreateAPIKey(ctx, u, "k")
		if err != nil {
			t.Fatal(err)
		}
		return pUser{name: u.Name, id: u.ID.String(), token: token, key: key}
	}
	invite := func(role account.Role, name, email string) pUser {
		inv, err := accounts.CreateInvite(ctx, owner, role, 7, "")
		if err != nil {
			t.Fatal(err)
		}
		u, token, err := accounts.AcceptInvite(ctx, inv.URL[strings.LastIndex(inv.URL, "/")+1:], name, email, "user-password")
		if err != nil {
			t.Fatal(err)
		}
		return withKey(u, token)
	}
	f := &privacyFix{pool: pool, mcps: map[string]*mcp.ClientSession{}}
	f.owner = withKey(owner, ownerToken)
	f.admin = invite(account.RoleAdmin, "Ada Admin", "admin@example.com")
	f.m = invite(account.RoleMember, "Mia Member", "member@example.com")
	f.o = invite(account.RoleMember, "Oscar Outsider", "outsider@example.com")

	f.hooks = &hookRecorder{bodies: map[string][]string{}}
	recv := httptest.NewServer(f.hooks)
	t.Cleanup(recv.Close)

	s := start(ctx, t, config.Config{DatabaseURL: url, ListenAddr: "127.0.0.1:0", DataDir: t.TempDir(), WebhookAllowPrivate: true})
	f.addr = s.addr
	f.build(t, recv.URL)
	return f
}

// build makes the fixture through the native API, as the Owner unless said.
func (f *privacyFix) build(t *testing.T, recvURL string) {
	t.Helper()
	ow := f.owner
	type idOnly struct {
		ID string `json:"id"`
	}
	var proj struct {
		ID     string `json:"id"`
		States []struct {
			ID string `json:"id"`
		} `json:"states"`
	}
	f.okInto(t, ow, `mutation { createProject(input: {key: "WRK", name: "Workbench"}) { id states { id } } }`, nil, &proj, "createProject")
	f.wID, f.wState = proj.ID, proj.States[0].ID
	// P starts as a workspace project: O is assigned there and notified,
	// before P turns private under a new key.
	f.okInto(t, ow, `mutation { createProject(input: {key: "ZEPHOLD", name: "Zephyr Vault", description: "Zephyr plans"}) { id states { id } } }`, nil, &proj, "createProject")
	f.pID = proj.ID
	for _, s := range proj.States {
		f.pStates = append(f.pStates, s.ID)
	}
	var iss struct {
		ID         string `json:"id"`
		Identifier string `json:"identifier"`
	}
	f.okInto(t, ow, `mutation($in: CreateIssueInput!) { createIssue(input: $in) { id identifier } }`,
		map[string]any{"in": map[string]any{"projectId": f.pID, "title": "Zephyr launch draft", "description": "Zephyr details", "assigneeId": f.o.id}}, &iss, "createIssue")
	f.pIssue = iss.ID
	f.okInto(t, ow, `mutation($id: ID!) { updateProject(id: $id, input: {key: "ZEPHYR", visibility: PRIVATE}) { id } }`,
		map[string]any{"id": f.pID}, &idOnly{}, "updateProject")
	f.okInto(t, ow, `mutation($p: ID!, $u: ID!) { addProjectMember(projectId: $p, userId: $u) { id } }`,
		map[string]any{"p": f.pID, "u": f.m.id}, &idOnly{}, "addProjectMember")
	// O joins W.
	f.okInto(t, f.o, `mutation($p: ID!, $u: ID!) { addProjectMember(projectId: $p, userId: $u) { id } }`,
		map[string]any{"p": f.wID, "u": f.o.id}, &idOnly{}, "addProjectMember")

	// Webhooks: one for the workspace, one for P.
	hook := func(path string, project any) string {
		var w idOnly
		f.okInto(t, ow, `mutation($in: CreateWebhookInput!) { createWebhook(input: $in) { id } }`, map[string]any{"in": map[string]any{
			"url": recvURL + path, "name": "hook " + path, "projectId": project, "resources": []string{"ISSUE", "COMMENT", "LABEL", "MILESTONE"},
		}}, &w, "createWebhook")
		return w.ID
	}
	hook("/all", nil)
	f.pWebhook = hook("/p", f.pID)

	// P: a custom state, a milestone, a label, a sub-issue, a comment
	// mentioning M, a file.
	var st idOnly
	f.okInto(t, ow, `mutation($p: ID!) { createState(projectId: $p, input: {name: "Zephyr Quietude", type: STARTED, color: "#123456"}) { id } }`,
		map[string]any{"p": f.pID}, &st, "createState")
	f.pState = st.ID
	f.pStates = append(f.pStates, st.ID)
	var ms idOnly
	f.okInto(t, ow, `mutation($p: ID!) { createMilestone(projectId: $p, input: {name: "Zephyr Obsidian"}) { id } }`,
		map[string]any{"p": f.pID}, &ms, "createMilestone")
	f.pMilestone = ms.ID
	var lbl idOnly
	f.okInto(t, ow, `mutation { createLabel(input: {name: "Backend", color: "#336699"}) { id } }`, nil, &lbl, "createLabel")
	f.labelID = lbl.ID
	f.okInto(t, ow, `mutation($id: ID!, $in: UpdateIssueInput!) { updateIssue(id: $id, input: $in) { id } }`, map[string]any{"id": f.pIssue,
		"in": map[string]any{"labelIds": []string{f.labelID}, "milestoneId": f.pMilestone, "stateId": f.pState}}, &idOnly{}, "updateIssue")
	f.okInto(t, ow, `mutation($in: CreateIssueInput!) { createIssue(input: $in) { id } }`,
		map[string]any{"in": map[string]any{"parentId": f.pIssue, "title": "Zephyr sub draft", "assigneeId": f.m.id}}, &iss, "createIssue")
	f.pSub = iss.ID
	var c idOnly
	f.okInto(t, ow, `mutation($i: ID!, $b: String!) { createComment(issueId: $i, body: $b) { id } }`,
		map[string]any{"i": f.pIssue, "b": fmt.Sprintf("Zephyr note for [%s](mention:%s)", f.m.name, f.m.id)}, &c, "createComment")
	f.pComment = c.ID
	f.okInto(t, ow, `mutation($i: ID!) { createComment(issueId: $i, body: "Zephyr sub note") { id } }`,
		map[string]any{"i": f.pSub}, &c, "createComment")
	f.pSubComment = c.ID
	f.pAttachment = f.upload(t, ow, f.pIssue, pAttachmentName, "Zephyr file body")

	// The moved issue: created in P with P's state and milestone, then moved.
	f.okInto(t, ow, `mutation($in: CreateIssueInput!) { createIssue(input: $in) { id identifier } }`, map[string]any{"in": map[string]any{
		"projectId": f.pID, "title": "Relocated task", "stateId": f.pState, "milestoneId": f.pMilestone}}, &iss, "createIssue")
	f.wMoved, f.movedFormer = iss.ID, iss.Identifier

	// W: an issue with a label, a milestone, a comment mentioning O, a file.
	f.okInto(t, ow, `mutation($in: CreateIssueInput!) { createIssue(input: $in) { id } }`, map[string]any{"in": map[string]any{
		"projectId": f.wID, "title": "Open work item", "labelIds": []string{f.labelID}}}, &iss, "createIssue")
	f.wIssue = iss.ID
	f.okInto(t, ow, `mutation($id: ID!, $p: ID!) { moveIssue(id: $id, projectId: $p) { id identifier } }`,
		map[string]any{"id": f.wMoved, "p": f.wID}, &iss, "moveIssue")
	f.wMovedIdent = iss.Identifier
	f.okInto(t, ow, `mutation($p: ID!) { createMilestone(projectId: $p, input: {name: "Daylight"}) { id } }`,
		map[string]any{"p": f.wID}, &ms, "createMilestone")
	f.wMilestone = ms.ID
	f.okInto(t, ow, `mutation($i: ID!, $b: String!) { createComment(issueId: $i, body: $b) { id } }`,
		map[string]any{"i": f.wIssue, "b": fmt.Sprintf("Open note for [%s](mention:%s)", f.o.name, f.o.id)}, &c, "createComment")
	f.wComment = c.ID
	f.wAttachment = f.upload(t, ow, f.wIssue, wAttachmentName, "open file body")

	// Git: one branch per project, received from a Forgejo hosting.
	var gc struct {
		Connection idOnly `json:"connection"`
		Secret     string `json:"secret"`
	}
	f.okInto(t, ow, `mutation { createGitConnection(input: {name: "forge", provider: FORGEJO}) { connection { id } secret } }`, nil, &gc, "createGitConnection")
	f.gitConn = gc.Connection.ID
	for i, branch := range []string{pBranch, wBranch} {
		body := fmt.Appendf(nil, `{"ref":"refs/heads/%s","after":"abc%d","commits":[],"repository":{"id":9,"full_name":"o/r","html_url":"https://f.test/o/r"}}`, branch, i)
		m := hmac.New(sha256.New, []byte(gc.Secret))
		m.Write(body)
		req, _ := http.NewRequest(http.MethodPost, "http://"+f.addr+"/api/git/"+f.gitConn, bytes.NewReader(body))
		req.Header.Set("X-Forgejo-Delivery", fmt.Sprintf("leak-%d", i))
		req.Header.Set("X-Forgejo-Event-Type", "push")
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(m.Sum(nil)))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("git push %s: %d", branch, resp.StatusCode)
		}
	}
	for _, id := range []string{f.pIssue, f.wIssue} {
		f.waitRows(t, `SELECT count(*) FROM git_links WHERE issue_id = $1`, id)
	}
	var dev struct {
		Development []idOnly `json:"development"`
	}
	f.okInto(t, ow, `query($id: String!) { issue(id: $id) { development { id } } }`, map[string]any{"id": f.pIssue}, &dev, "issue")
	if len(dev.Development) != 1 {
		t.Fatalf("development of P's issue = %+v", dev)
	}
	f.pGitItem = dev.Development[0].ID

	f.secrets = append([]string{
		f.pID, "ZEPHYR", "ZEPHOLD", "Zephyr", "zephyr", f.movedFormer,
		f.pState, f.pMilestone, f.pIssue, f.pSub, f.pComment, f.pSubComment, f.pAttachment, f.pWebhook, f.pGitItem,
	}, f.pStates...)
	rows, err := f.pool.Query(context.Background(), `SELECT id::text FROM notifications WHERE issue_id IN ($1, $2)`, f.pIssue, f.pSub)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		f.secrets = append(f.secrets, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

// waitRows polls until query (one count) is at least 1.
func (f *privacyFix) waitRows(t *testing.T, query string, args ...any) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var n int
		if err := f.pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no rows within 10s: %s %v", query, args)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// --- calls -------------------------------------------------------------

type gqlAnswer struct {
	raw    string
	Data   map[string]json.RawMessage `json:"data"`
	Errors []struct {
		Message    string         `json:"message"`
		Extensions map[string]any `json:"extensions"`
	} `json:"errors"`
}

func (a gqlAnswer) code() string {
	if len(a.Errors) == 0 {
		return ""
	}
	c, _ := a.Errors[0].Extensions["code"].(string)
	return c
}

func (f *privacyFix) gql(t *testing.T, path string, u pUser, query string, vars map[string]any) gqlAnswer {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"query": query, "variables": vars})
	req, _ := http.NewRequest(http.MethodPost, "http://"+f.addr+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if path == "/api/graphql" {
		req.AddCookie(&http.Cookie{Name: authn.CookieName, Value: u.token})
	} else {
		req.Header.Set("Authorization", u.key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	a := gqlAnswer{raw: string(raw)}
	if err := json.Unmarshal(raw, &a); err != nil {
		t.Fatalf("%s: %d %s", path, resp.StatusCode, raw)
	}
	return a
}

func (f *privacyFix) native(t *testing.T, u pUser, query string, vars map[string]any) gqlAnswer {
	t.Helper()
	return f.gql(t, "/api/graphql", u, query, vars)
}

func (f *privacyFix) linear(t *testing.T, u pUser, query string, vars map[string]any) gqlAnswer {
	t.Helper()
	return f.gql(t, "/graphql", u, query, vars)
}

// okInto runs a native call that must succeed and decodes data[field].
func (f *privacyFix) okInto(t *testing.T, u pUser, query string, vars map[string]any, out any, field string) {
	t.Helper()
	a := f.native(t, u, query, vars)
	if len(a.Errors) > 0 {
		t.Fatalf("%s: %s", field, a.raw)
	}
	if err := json.Unmarshal(a.Data[field], out); err != nil {
		t.Fatalf("%s: %v: %s", field, err, a.raw)
	}
}

// upload posts a file to an issue with u's session and returns its id.
func (f *privacyFix) upload(t *testing.T, u pUser, issueID, name, content string) string {
	t.Helper()
	code, body := f.uploadRaw(t, u, issueID, name, content)
	if code != http.StatusCreated {
		t.Fatalf("upload %s: %d %s", name, code, body)
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	return out.ID
}

func (f *privacyFix) uploadRaw(t *testing.T, u pUser, issueID, name, content string) (int, string) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("issueId", issueID)
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte(content))
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, "http://"+f.addr+"/api/attachments", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(&http.Cookie{Name: authn.CookieName, Value: u.token})
	return f.send(t, req)
}

// download gets a file with u's session (key false) or API key (key true).
func (f *privacyFix) download(t *testing.T, u pUser, id, name string, key bool) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, "http://"+f.addr+"/api/attachments/"+id+"/"+name, nil)
	if key {
		req.Header.Set("Authorization", "Bearer "+u.key)
	} else {
		req.AddCookie(&http.Cookie{Name: authn.CookieName, Value: u.token})
	}
	return f.send(t, req)
}

func (f *privacyFix) send(t *testing.T, req *http.Request) (int, string) {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

type bearerKey string

func (k bearerKey) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(k))
	return http.DefaultTransport.RoundTrip(r)
}

// tool calls an MCP tool as u and returns its text and whether it failed.
func (f *privacyFix) tool(t *testing.T, u pUser, name string, args map[string]any) (string, bool) {
	t.Helper()
	f.mu.Lock()
	s := f.mcps[u.id]
	if s == nil {
		c := mcp.NewClient(&mcp.Implementation{Name: "leak-test", Version: "0"}, nil)
		var err error
		s, err = c.Connect(context.Background(), &mcp.StreamableClientTransport{
			Endpoint: "http://" + f.addr + "/mcp", HTTPClient: &http.Client{Transport: bearerKey(u.key)},
			MaxRetries: -1, DisableStandaloneSSE: true,
		}, nil)
		if err != nil {
			f.mu.Unlock()
			t.Fatalf("mcp connect: %v", err)
		}
		f.mcps[u.id] = s
	}
	f.mu.Unlock()
	if args == nil {
		args = map[string]any{}
	}
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

// --- checks ------------------------------------------------------------

var tokenRe = regexp.MustCompile(`[A-Za-z0-9_\-+/]{16,}=*`)

// expand returns s with every base64 token decoded next to it: cursors carry
// ids inside.
func expand(s string) string {
	var b strings.Builder
	b.WriteString(s)
	for _, tok := range tokenRe.FindAllString(s, -1) {
		for _, enc := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding, base64.StdEncoding, base64.RawStdEncoding} {
			d, err := enc.DecodeString(tok)
			if err != nil {
				continue
			}
			if len(d) == 16 {
				b.WriteString(" " + uuid.UUID(d).String())
			} else if utf8.Valid(d) {
				b.WriteString(" " + string(d))
			}
			break
		}
	}
	return b.String()
}

// leaks returns the secrets found in body; asked are the refs the caller
// sent itself, which an error may repeat.
func (f *privacyFix) leaks(body string, asked ...string) []string {
	for _, a := range asked {
		if a == "" {
			// Replacing "" would split every secret apart.
			continue
		}
		body = strings.ReplaceAll(body, a, "<asked>")
	}
	body = expand(body)
	var out []string
	for _, s := range f.secrets {
		if s != "" && strings.Contains(body, s) {
			out = append(out, s)
		}
	}
	return out
}

func (f *privacyFix) noLeak(t *testing.T, label, body string, asked ...string) {
	t.Helper()
	if l := f.leaks(body, asked...); len(l) > 0 {
		t.Errorf("%s: outsider gets %q:\n%s", label, l, cut(body))
	}
}

func has(t *testing.T, label, body string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("%s: answer lacks %q:\n%s", label, w, cut(body))
		}
	}
}

func cut(s string) string {
	if len(s) > 3000 {
		return s[:3000] + "…"
	}
	return s
}

// sameAsMissing: as O, the hidden ref answers exactly like the missing one
// (the ref itself aside) and gives away nothing of P.
func (f *privacyFix) sameAsMissing(t *testing.T, label string, call func(ref string) string, hidden, missing string) string {
	t.Helper()
	h := call(hidden)
	m := strings.ReplaceAll(call(missing), missing, hidden)
	if h != m {
		t.Errorf("%s: hidden %q answers\n  %s\nmissing %q answers\n  %s", label, hidden, cut(h), missing, cut(m))
	}
	f.noLeak(t, label, h, hidden)
	return h
}

// missingFor returns a ref of the same form as ref that names nothing.
func missingFor(ref string) string {
	if _, err := uuid.Parse(ref); err == nil {
		return uuid.NewString()
	}
	r := strings.NewReplacer("ZEPHOLD", "QWERTYU", "ZEPHYR", "QWERTY", "zephyr", "qwerty", "Zephyr", "Qwerty")
	return r.Replace(ref)
}

// nativeRef: O reads ref like a missing one; M and the Admin read it.
func (f *privacyFix) nativeRef(t *testing.T, label, query string, ref string, want ...string) {
	t.Helper()
	f.gqlRef(t, "/api/graphql", label, query, ref, []pUser{f.m, f.admin}, want...)
}

func (f *privacyFix) linearRef(t *testing.T, label, query string, ref string, want ...string) {
	t.Helper()
	f.gqlRef(t, "/graphql", label, query, ref, []pUser{f.m, f.admin}, want...)
}

// gqlRef: O reads ref like a missing one; readers read it with want.
func (f *privacyFix) gqlRef(t *testing.T, path, label, query string, ref string, readers []pUser, want ...string) {
	t.Helper()
	f.sameAsMissing(t, label, func(r string) string {
		return f.gql(t, path, f.o, query, map[string]any{"ref": r}).raw
	}, ref, missingFor(ref))
	for _, u := range readers {
		a := f.gql(t, path, u, query, map[string]any{"ref": ref})
		if len(a.Errors) > 0 {
			t.Errorf("%s as %s: %s", label, u.name, a.raw)
			continue
		}
		has(t, label+" as "+u.name, a.raw, want...)
	}
}

// writeRef: O's write naming a hidden ref fails exactly like one naming a
// missing ref, with code: NOT_FOUND (for a ref in the input, INVALID_INPUT
// with reason not_found), or FORBIDDEN for writes only admins may make,
// which refuse before looking anything up.
func (f *privacyFix) writeRef(t *testing.T, path, label, query string, vars func(ref string) map[string]any, ref, code string) {
	t.Helper()
	h := f.sameAsMissing(t, label, func(r string) string { return f.gql(t, path, f.o, query, vars(r)).raw }, ref, missingFor(ref))
	var a gqlAnswer
	_ = json.Unmarshal([]byte(h), &a)
	got := a.code()
	if got == "INVALID_INPUT" && len(a.Errors) > 0 && a.Errors[0].Extensions["reason"] == "not_found" {
		// A ref in the input that names nothing: the input's not found.
		got = "NOT_FOUND"
	}
	if code != "" && got != code {
		t.Errorf("%s: code %q, want %q: %s", label, a.code(), code, h)
	}
}

// toolRef: O's tool call naming hidden answers like one naming a missing ref.
func (f *privacyFix) toolRef(t *testing.T, label, tool string, args func(ref string) map[string]any, ref string, memberOK bool, want ...string) {
	t.Helper()
	f.sameAsMissing(t, label, func(r string) string {
		text, isErr := f.tool(t, f.o, tool, args(r))
		if !isErr {
			t.Errorf("%s(%s): outsider gets no error: %s", tool, r, cut(text))
		}
		return text
	}, ref, missingFor(ref))
	if !memberOK {
		return
	}
	for _, u := range []pUser{f.m, f.admin} {
		text, isErr := f.tool(t, u, tool, args(ref))
		if isErr {
			t.Errorf("%s as %s: %s", label, u.name, text)
			continue
		}
		has(t, label+" as "+u.name, text, want...)
	}
}

// --- sweeps ------------------------------------------------------------

// sweep reads every probed field of a type, as each user. The outsider's
// answers must hold nothing of P; the member's and the admin's must hold
// what want lists, so the sweep is not empty.
type sweep struct {
	name  string
	query string // %s is the selection; $ref an object of each
	typ   string
	depth int
	// each lists the objects read one at a time: W's for O, W's and P's for
	// the others. nil: the query runs once.
	each func(f *privacyFix, u pUser) []string
	// want is what M and the Admin must find; seen what O must find.
	want, seen func(f *privacyFix, u pUser) []string
}

func (f *privacyFix) both(u pUser, w, p []string) []string {
	if u.id == f.o.id {
		return w
	}
	return append(slices.Clone(w), p...)
}

func sweeps(api string) []sweep {
	none := func(*privacyFix, pUser) []string { return nil }
	if api == "native" {
		return []sweep{
			{name: "projects", query: `{ projects(includeArchived: true, first: 10) { nodes { %s} } }`, typ: "Project", depth: 1,
				want: func(f *privacyFix, _ pUser) []string { return []string{f.pID, f.pState, f.pMilestone, "ZEPHYR"} },
				seen: func(f *privacyFix, _ pUser) []string { return []string{f.wID} }},
			{name: "issues", query: `{ issues(filter: {includeArchived: true}, first: 10) { totalCount nodes { %s} } }`, typ: "Issue", depth: 1,
				want: func(f *privacyFix, _ pUser) []string {
					return []string{f.pIssue, f.pSub, f.pComment, f.pAttachment, f.pMilestone, f.pState, pBranch}
				},
				seen: func(f *privacyFix, _ pUser) []string {
					return []string{f.wIssue, f.wMoved, f.wComment, f.wAttachment, wBranch}
				}},
			{name: "inbox", query: `{ inbox(first: 10) { nodes { %s} } }`, typ: "InboxItem", depth: 2,
				want: func(f *privacyFix, u pUser) []string {
					if u.id == f.m.id {
						return []string{f.pIssue, "Zephyr"}
					}
					return nil
				},
				seen: func(f *privacyFix, _ pUser) []string { return []string{f.wIssue} }},
			{name: "project", query: `query($ref: String!) { project(id: $ref) { %s} }`, typ: "Project", depth: 2,
				each: func(f *privacyFix, u pUser) []string { return f.both(u, []string{f.wID}, []string{f.pID}) },
				want: func(f *privacyFix, _ pUser) []string { return []string{f.pID, f.pState, f.pMilestone, f.pIssue} },
				seen: func(f *privacyFix, _ pUser) []string { return []string{f.wID, f.wMilestone} }},
			{name: "issue", query: `query($ref: String!) { issue(id: $ref) { %s} }`, typ: "Issue", depth: 2,
				each: func(f *privacyFix, u pUser) []string {
					return f.both(u, []string{f.wIssue, f.wMoved}, []string{f.pIssue, f.pSub})
				},
				want: func(f *privacyFix, _ pUser) []string {
					return []string{f.pIssue, f.pSub, f.pComment, f.pAttachment, f.pMilestone, f.pState, pBranch, f.pGitItem, "ZEPHYR-1"}
				},
				seen: func(f *privacyFix, _ pUser) []string {
					return []string{f.wIssue, f.wMoved, f.wComment, f.wAttachment, wBranch, `"fromHidden":true`}
				}},
			{name: "milestone", query: `query($ref: ID!) { milestone(id: $ref) { %s} }`, typ: "Milestone", depth: 2,
				each: func(f *privacyFix, u pUser) []string {
					return f.both(u, []string{f.wMilestone}, []string{f.pMilestone})
				},
				want: func(f *privacyFix, _ pUser) []string { return []string{f.pMilestone, f.pIssue, f.pID} },
				seen: func(f *privacyFix, _ pUser) []string { return []string{f.wMilestone} }},
		}
	}
	return []sweep{
		{name: "teams", query: `{ teams(first: 10) { nodes { %s} } }`, typ: "Team", depth: 1,
			want: func(f *privacyFix, _ pUser) []string { return []string{f.pID, f.pStates[0], f.pIssue} },
			seen: func(f *privacyFix, _ pUser) []string { return []string{f.wID, f.wIssue} }},
		{name: "issues", query: `{ issues(first: 10, includeArchived: true) { nodes { %s} } }`, typ: "Issue", depth: 1,
			want: func(f *privacyFix, _ pUser) []string {
				return []string{f.pIssue, f.pSub, f.pComment, f.pAttachment, f.pState}
			},
			seen: func(f *privacyFix, _ pUser) []string { return []string{f.wIssue, f.wMoved, f.wComment} }},
		{name: "workflowStates", query: `{ workflowStates(first: 50) { nodes { %s} } }`, typ: "WorkflowState", depth: 1,
			want: func(f *privacyFix, _ pUser) []string { return f.pStates },
			seen: func(f *privacyFix, _ pUser) []string { return []string{f.wState} }},
		{name: "comments", query: `query($ref: ID) { comments(filter: {issue: {id: {eq: $ref}}}, first: 10) { nodes { %s} } }`, typ: "Comment", depth: 1,
			each: func(f *privacyFix, u pUser) []string { return f.both(u, []string{f.wIssue}, []string{f.pIssue}) },
			want: func(f *privacyFix, _ pUser) []string { return []string{f.pComment, f.pIssue} },
			seen: func(f *privacyFix, _ pUser) []string { return []string{f.wComment} }},
		{name: "projects", query: `{ projects(first: 10) { nodes { %s} } }`, typ: "Project", depth: 1,
			want: func(f *privacyFix, _ pUser) []string { return []string{f.pMilestone, f.pID} },
			seen: func(f *privacyFix, _ pUser) []string { return []string{f.wMilestone} }},
		{name: "users", query: `{ users(first: 10) { nodes { %s} } }`, typ: "User", depth: 1,
			want: func(f *privacyFix, _ pUser) []string { return []string{f.pSub} },
			seen: func(f *privacyFix, _ pUser) []string { return []string{f.m.id} }},
		{name: "organization", query: `{ organization { %s} }`, typ: "Organization", depth: 1,
			want: func(f *privacyFix, _ pUser) []string { return []string{f.pID} },
			seen: func(f *privacyFix, _ pUser) []string { return []string{f.wID} }},
		{name: "searchIssues", query: `{ searchIssues(term: "Zephyr", first: 10) { %s} }`, typ: "IssueSearchPayload", depth: 1,
			want: func(f *privacyFix, _ pUser) []string { return []string{f.pIssue, f.pSub} },
			seen: none},
		{name: "issueSearch", query: `{ issueSearch(query: "Zephyr", first: 10) { %s} }`, typ: "IssueConnection", depth: 1,
			want: func(f *privacyFix, _ pUser) []string { return []string{f.pIssue, f.pSub} },
			seen: none},
		{name: "branch", query: `{ issueVcsBranchSearch(branchName: "` + pBranch + `") { %s} }`, typ: "Issue", depth: 1,
			want: func(f *privacyFix, _ pUser) []string { return []string{f.pIssue} },
			seen: none},
		{name: "team", query: `query($ref: String!) { team(id: $ref) { %s} }`, typ: "Team", depth: 2,
			each: func(f *privacyFix, u pUser) []string { return f.both(u, []string{f.wID}, []string{f.pID}) },
			want: func(f *privacyFix, _ pUser) []string { return []string{f.pID, f.pState, f.pIssue} },
			seen: func(f *privacyFix, _ pUser) []string { return []string{f.wID, f.wIssue} }},
		{name: "issue", query: `query($ref: String!) { issue(id: $ref) { %s} }`, typ: "Issue", depth: 2,
			each: func(f *privacyFix, u pUser) []string {
				return f.both(u, []string{f.wIssue, f.wMoved}, []string{f.pIssue, f.pSub})
			},
			want: func(f *privacyFix, _ pUser) []string {
				return []string{f.pIssue, f.pSub, f.pComment, f.pAttachment, f.pMilestone}
			},
			seen: func(f *privacyFix, _ pUser) []string { return []string{f.wIssue, f.wMoved, f.wComment} }},
		{name: "comment", query: `query($ref: String) { comment(id: $ref) { %s} }`, typ: "Comment", depth: 2,
			each: func(f *privacyFix, u pUser) []string { return f.both(u, []string{f.wComment}, []string{f.pComment}) },
			want: func(f *privacyFix, _ pUser) []string { return []string{f.pComment, f.pIssue, f.pID} },
			seen: func(f *privacyFix, _ pUser) []string { return []string{f.wComment, f.wIssue} }},
		{name: "project", query: `query($ref: String!) { project(id: $ref) { %s} }`, typ: "Project", depth: 2,
			each: func(f *privacyFix, u pUser) []string {
				return f.both(u, []string{f.wMilestone}, []string{f.pMilestone})
			},
			want: func(f *privacyFix, _ pUser) []string { return []string{f.pMilestone, f.pID} },
			seen: func(f *privacyFix, _ pUser) []string { return []string{f.wMilestone, f.wID} }},
		{name: "workflowState", query: `query($ref: String!) { workflowState(id: $ref) { %s} }`, typ: "WorkflowState", depth: 2,
			each: func(f *privacyFix, u pUser) []string { return f.both(u, []string{f.wState}, []string{f.pState}) },
			want: func(f *privacyFix, _ pUser) []string { return []string{f.pState, f.pID} },
			seen: func(f *privacyFix, _ pUser) []string { return []string{f.wState} }},
		{name: "user", query: `query($ref: String!) { user(id: $ref) { %s} }`, typ: "User", depth: 1,
			each: func(f *privacyFix, _ pUser) []string { return []string{f.m.id, f.owner.id} },
			want: func(f *privacyFix, _ pUser) []string { return []string{f.pSub} },
			seen: func(f *privacyFix, _ pUser) []string { return []string{f.m.id} }},
		{name: "viewer", query: `{ viewer { %s} }`, typ: "User", depth: 1,
			want: func(f *privacyFix, u pUser) []string {
				if u.id == f.m.id {
					return []string{f.pSub}
				}
				return nil
			},
			seen: none},
	}
}

// runSweeps runs the sweeps of api as O, M and the Admin.
func (f *privacyFix) runSweeps(t *testing.T, api string) {
	a := map[string]gqlAPI{"native": nativeAPI(), "linear": linearAPI()}[api]
	path := map[string]string{"native": "/api/graphql", "linear": "/graphql"}[api]
	for _, sw := range sweeps(api) {
		t.Run(sw.name, func(t *testing.T) {
			query := fmt.Sprintf(sw.query, newSelector(a).sel(sw.typ, sw.depth))
			for _, u := range []pUser{f.o, f.m, f.admin} {
				refs := []string{""}
				if sw.each != nil {
					refs = sw.each(f, u)
				}
				var all strings.Builder
				for _, ref := range refs {
					var vars map[string]any
					if ref != "" {
						vars = map[string]any{"ref": ref}
					}
					ans := f.gql(t, path, u, query, vars)
					if len(ans.Errors) > 0 || len(ans.Data) == 0 {
						t.Errorf("%s %s as %s: %s", sw.name, ref, u.name, cut(ans.raw))
					}
					all.WriteString(ans.raw)
				}
				if u.id == f.o.id {
					f.noLeak(t, sw.name, all.String())
					has(t, sw.name+" as "+u.name, all.String(), sw.seen(f, u)...)
				} else {
					has(t, sw.name+" as "+u.name, all.String(), sw.want(f, u)...)
				}
			}
		})
	}
}

// --- the matrix ----------------------------------------------------------

// probe is one row of the matrix: what it covers (api:Type.field,
// mcp:tool, route:pattern) and how it is checked.
type probe struct {
	name   string
	covers []string
	run    func(*testing.T, *privacyFix)
}

func nat(fields ...string) []string { return prefixed("native:", fields) }
func lin(fields ...string) []string { return prefixed("linear:", fields) }
func tools(names ...string) []string {
	return prefixed("mcp:", names)
}

func prefixed(p string, xs []string) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = p + x
	}
	return out
}

func cat(xs ...[]string) []string { return slices.Concat(xs...) }

var privacyProbes = []probe{
	{name: "native sweeps", covers: cat(nat("Query.projects", "Query.issues", "Query.inbox", "Query.project", "Query.issue", "Query.milestone"),
		[]string{"route:/api/graphql"}),
		run: func(t *testing.T, f *privacyFix) { f.runSweeps(t, "native") }},
	{name: "linear sweeps", covers: cat(lin("Query.teams", "Query.issues", "Query.workflowStates", "Query.comments", "Query.projects",
		"Query.users", "Query.organization", "Query.searchIssues", "Query.issueSearch", "Query.issueVcsBranchSearch", "Query.team",
		"Query.issue", "Query.comment", "Query.project", "Query.workflowState", "Query.user", "Query.viewer"), []string{"route:/graphql"}),
		run: func(t *testing.T, f *privacyFix) { f.runSweeps(t, "linear") }},

	{name: "native objects by ref", covers: nat("Query.project", "Query.issue", "Query.milestone", "Query.issueMoveImpact", "Query.issues"),
		run: func(t *testing.T, f *privacyFix) {
			for _, ref := range []string{f.pID, "ZEPHYR", "ZEPHOLD", "zephyr"} {
				f.nativeRef(t, "project "+ref, `query($ref: String!) { project(id: $ref) { id } }`, ref, f.pID)
			}
			for _, ref := range []string{f.pIssue, "ZEPHYR-1", "ZEPHOLD-1", "zephyr-1"} {
				f.nativeRef(t, "issue "+ref, `query($ref: String!) { issue(id: $ref) { id } }`, ref, f.pIssue)
			}
			for _, ref := range []string{f.pSub, "ZEPHYR-2"} {
				f.nativeRef(t, "issue "+ref, `query($ref: String!) { issue(id: $ref) { id } }`, ref, f.pSub)
			}
			// The moved issue is W's now; its identifier from P names P.
			f.nativeRef(t, "issue by its identifier in P", `query($ref: String!) { issue(id: $ref) { id } }`, f.movedFormer, f.wMoved)
			f.nativeRef(t, "issues by the moved issue's identifier in P", `query($ref: String!) { issues(filter: {search: $ref}) { totalCount nodes { id } } }`,
				f.movedFormer, f.wMoved)
			f.nativeRef(t, "milestone", `query($ref: ID!) { milestone(id: $ref) { id } }`, f.pMilestone, f.pMilestone)
			impact := `{ unassigned { id } followersLosingAccess }`
			// Into W nobody loses access; into P, O (who follows W's issue) would.
			f.nativeRef(t, "move impact of P's issue", `query($ref: ID!) { issueMoveImpact(issueId: $ref, projectId: "`+f.wID+`") `+impact+` }`,
				f.pIssue, `{"unassigned":[],"followersLosingAccess":0}`)
			f.gqlRef(t, "/api/graphql", "move impact into P",
				`query($ref: ID!) { issueMoveImpact(issueId: "`+f.wIssue+`", projectId: $ref) `+impact+` }`, f.pID, []pUser{f.m, f.admin},
				`{"unassigned":[],"followersLosingAccess":1}`)
			for _, c := range []struct{ name, filter, ref, typ, want string }{
				{"project", `{project: {eq: $ref}}`, f.pID, "ID!", f.pIssue},
				{"state", `{state: {eq: $ref}}`, f.pState, "ID!", f.pIssue},
				{"milestone", `{milestone: {eq: $ref}}`, f.pMilestone, "ID!", f.pIssue},
				{"parent", `{parent: {eq: $ref}}`, f.pIssue, "ID!", f.pSub},
				{"parent state", `{parentState: {eq: $ref}}`, f.pState, "ID!", f.pSub},
				{"search by identifier", `{search: $ref}`, "ZEPHYR-1", "String!", f.pIssue},
				{"search by former identifier", `{search: $ref}`, "ZEPHOLD-1", "String!", f.pIssue},
				{"search by word", `{search: $ref}`, "Zephyr", "String!", f.pIssue},
			} {
				f.nativeRef(t, "issues by "+c.name, `query($ref: `+c.typ+`) { issues(filter: `+c.filter+`) { totalCount nodes { id } } }`, c.ref, c.want)
			}
		}},
	{name: "native counts and inbox", covers: nat("Query.issues", "Query.inbox", "Query.inboxUnreadCount", "Project.accessImpact"),
		run: func(t *testing.T, f *privacyFix) {
			count := func(u pUser, filter string) int {
				var c struct {
					TotalCount int `json:"totalCount"`
				}
				f.okInto(t, u, `{ issues(filter: `+filter+`) { totalCount } }`, nil, &c, "issues")
				return c.TotalCount
			}
			w := count(f.owner, fmt.Sprintf(`{project: {eq: "%s"}}`, f.wID))
			p := count(f.owner, fmt.Sprintf(`{project: {eq: "%s"}}`, f.pID))
			if w != 2 || p != 2 {
				t.Fatalf("fixture counts: W %d, P %d", w, p)
			}
			for _, c := range []struct {
				u    pUser
				want int
			}{{f.o, w}, {f.m, w + p}, {f.admin, w + p}} {
				if got := count(c.u, "{}"); got != c.want {
					t.Errorf("%s counts %d issues, want %d", c.u.name, got, c.want)
				}
			}

			// O was notified on P's issue while P was a workspace project:
			// the notification is kept, and hidden.
			var hidden int
			if err := f.pool.QueryRow(context.Background(), `SELECT count(*) FROM notifications WHERE user_id = $1 AND issue_id = $2`,
				f.o.id, f.pIssue).Scan(&hidden); err != nil || hidden == 0 {
				t.Fatalf("O's notifications on P's issue: %d %v", hidden, err)
			}
			var inbox struct {
				Inbox struct {
					Nodes []struct {
						Issue struct {
							ID string `json:"id"`
						} `json:"issue"`
					} `json:"nodes"`
				} `json:"inbox"`
				Unread int `json:"inboxUnreadCount"`
			}
			q := `{ inbox { nodes { issue { id } } } inboxUnreadCount }`
			a := f.native(t, f.o, q, nil)
			f.noLeak(t, "O's inbox", a.raw)
			if err := json.Unmarshal(a.Data["inbox"], &inbox.Inbox); err != nil {
				t.Fatal(err)
			}
			_ = json.Unmarshal(a.Data["inboxUnreadCount"], &inbox.Unread)
			if len(inbox.Inbox.Nodes) != 1 || inbox.Inbox.Nodes[0].Issue.ID != f.wIssue || inbox.Unread != 1 {
				t.Errorf("O's inbox: %s", a.raw)
			}
			a = f.native(t, f.m, q, nil)
			has(t, "M's inbox", a.raw, f.pIssue)

			// The access a change would take away counts W's issues only.
			imp := `query($p: String!, $u: ID!) { project(id: $p) { accessImpact(removeUserId: $u) { usersLosingAccess issuesUnassigned } } }`
			a = f.native(t, f.o, imp, map[string]any{"p": f.wID, "u": f.o.id})
			if len(a.Errors) > 0 || !strings.Contains(a.raw, `{"usersLosingAccess":0,"issuesUnassigned":0}`) {
				t.Errorf("O's access impact on W: %s", a.raw)
			}
			a = f.native(t, f.m, imp, map[string]any{"p": f.pID, "u": f.m.id})
			if len(a.Errors) > 0 || !strings.Contains(a.raw, `{"usersLosingAccess":1,"issuesUnassigned":1}`) {
				t.Errorf("M's access impact on P: %s", a.raw)
			}
		}},
	{name: "native admin-only reads", covers: nat("Query.webhooks", "Query.webhook", "Webhook.project", "Webhook.deliveries"),
		run: func(t *testing.T, f *privacyFix) {
			for _, u := range []pUser{f.o, f.m} {
				a := f.native(t, u, `{ webhooks { id project { id } } }`, nil)
				if a.code() != "FORBIDDEN" {
					t.Errorf("%s lists webhooks: %s", u.name, a.raw)
				}
				f.noLeak(t, "webhooks", a.raw)
			}
			f.gqlRef(t, "/api/graphql", "webhook", `query($ref: ID!) { webhook(id: $ref) { id project { id } } }`, f.pWebhook,
				[]pUser{f.admin}, f.pID)
			has(t, "admin's webhooks", f.native(t, f.admin, `{ webhooks { id project { id } } }`, nil).raw, f.pWebhook, f.pID)

			// P's webhook's deliveries name P's issues and comments: admins only.
			deliveries := `query($ref: ID!) { webhook(id: $ref) { id deliveries { entityId resource } } }`
			vars := func(r string) map[string]any { return map[string]any{"ref": r} }
			f.writeRef(t, "/api/graphql", "webhook deliveries", deliveries, vars, f.pWebhook, "FORBIDDEN")
			if a := f.native(t, f.m, deliveries, vars(f.pWebhook)); a.code() != "FORBIDDEN" {
				t.Errorf("M reads deliveries: %s", a.raw)
			}
			has(t, "admin's deliveries", f.native(t, f.admin, deliveries, vars(f.pWebhook)).raw, f.pComment)

			// Git connections: for admins only, whatever the id.
			for _, u := range []pUser{f.o, f.m} {
				if a := f.native(t, u, `{ gitConnections { id } }`, nil); a.code() != "FORBIDDEN" {
					t.Errorf("%s lists git connections: %s", u.name, a.raw)
				}
			}
			f.writeRef(t, "/api/graphql", "gitConnection", `query($ref: ID!) { gitConnection(id: $ref) { id events { id } } }`,
				func(r string) map[string]any { return map[string]any{"ref": r} }, f.gitConn, "FORBIDDEN")
			has(t, "admin's git connections", f.native(t, f.admin, `{ gitConnections { id } }`, nil).raw, f.gitConn)
		}},
	{name: "linear fields that are never filled", run: func(t *testing.T, f *privacyFix) {
		// The fields listed as never returned answer null, empty or 0, also
		// to a member on P's issue.
		q := `query($i: String!) {
			issueLabels { nodes { team { id } } }
			organization { customerCount }
			issue(id: $i) {
				reactions { issue { id } comment { id } }
				sharedAccess { sharedWithCount }
				team { pinnedResources { team { id } } resourceSections { team { id } } }
				comments { nodes { reactions { issue { id } comment { id } } documentContent { issue { id } project { id } } } }
				project { documentContent { issue { id } project { id } } }
			} }`
		for _, c := range []struct {
			u     pUser
			issue string
		}{{f.o, "WRK-1"}, {f.m, "ZEPHYR-1"}, {f.admin, "ZEPHYR-1"}} {
			a := f.linear(t, c.u, q, map[string]any{"i": c.issue})
			var data any
			if err := json.Unmarshal(a.Data["issue"], &data); len(a.Errors) > 0 || err != nil || data == nil {
				t.Fatalf("%s: %s", c.u.name, a.raw)
			}
			for name, v := range a.Data {
				var d any
				_ = json.Unmarshal(v, &d)
				if leaf := filledLeaf(d); leaf != "" {
					t.Errorf("%s: %s has %s: %s", c.u.name, name, leaf, a.raw)
				}
			}
		}
	}},
	{name: "linear objects by ref", covers: lin("Query.team", "Query.workflowState", "Query.issue", "Query.comment", "Query.project",
		"Query.issueVcsBranchSearch", "Query.searchIssues", "Query.issueSearch", "Query.issues", "Query.comments", "Query.workflowStates",
		"Query.projects", "Query.webhook", "Query.webhooks", "Webhook.team", "Webhook.failures"),
		run: func(t *testing.T, f *privacyFix) {
			for _, ref := range []string{f.pID, "ZEPHYR", "ZEPHOLD"} {
				f.linearRef(t, "team "+ref, `query($ref: String!) { team(id: $ref) { id } }`, ref, f.pID)
			}
			f.linearRef(t, "workflowState", `query($ref: String!) { workflowState(id: $ref) { id } }`, f.pState, f.pState)
			for _, ref := range []string{f.pIssue, "ZEPHYR-1", "ZEPHOLD-1", f.pSub, "ZEPHYR-2"} {
				want := f.pIssue
				if ref == f.pSub || ref == "ZEPHYR-2" {
					want = f.pSub
				}
				f.linearRef(t, "issue "+ref, `query($ref: String!) { issue(id: $ref) { id } }`, ref, want)
			}
			f.linearRef(t, "issue by its identifier in P", `query($ref: String!) { issue(id: $ref) { id } }`, f.movedFormer, f.wMoved)
			f.linearRef(t, "searchIssues by the moved issue's identifier in P", `query($ref: String!) { searchIssues(term: $ref) { totalCount nodes { id } } }`,
				f.movedFormer, f.wMoved)
			f.linearRef(t, "comment", `query($ref: String) { comment(id: $ref) { id } }`, f.pComment, f.pComment)
			f.linearRef(t, "project (milestone)", `query($ref: String!) { project(id: $ref) { id } }`, f.pMilestone, f.pMilestone)
			f.linearRef(t, "branch", `query($ref: String!) { issueVcsBranchSearch(branchName: $ref) { id } }`, pBranch, f.pIssue)
			f.linearRef(t, "searchIssues by word", `query($ref: String!) { searchIssues(term: $ref) { totalCount nodes { id } } }`, "Zephyr", f.pIssue)
			f.linearRef(t, "searchIssues by identifier", `query($ref: String!) { searchIssues(term: $ref) { totalCount nodes { id } } }`, "ZEPHYR-1", f.pIssue)
			f.linearRef(t, "searchIssues in P", `query($ref: String) { searchIssues(term: "draft", teamId: $ref) { totalCount nodes { id } } }`, f.pID, f.pIssue)
			f.linearRef(t, "issueSearch by word", `query($ref: String) { issueSearch(query: $ref) { nodes { id } } }`, "Zephyr", f.pIssue)
			for _, c := range []struct{ name, filter, ref string }{
				{"team", `{team: {id: {eq: $ref}}}`, f.pID},
				{"team key", `{team: {key: {eq: $ref}}}`, "ZEPHYR"},
				{"state", `{state: {id: {eq: $ref}}}`, f.pState},
				{"project", `{project: {id: {eq: $ref}}}`, f.pMilestone},
				{"parent", `{parent: {id: {eq: $ref}}}`, f.pIssue},
			} {
				typ := "ID"
				if c.name == "team key" {
					typ = "String"
				}
				want := f.pIssue
				if c.name == "parent" {
					want = f.pSub
				}
				f.linearRef(t, "issues by "+c.name, `query($ref: `+typ+`) { issues(filter: `+c.filter+`) { nodes { id } } }`, c.ref, want)
			}
			f.linearRef(t, "comments of P's issue", `query($ref: ID) { comments(filter: {issue: {id: {eq: $ref}}}) { nodes { id } } }`, f.pIssue, f.pComment)
			f.linearRef(t, "workflowStates of P", `query($ref: ID) { workflowStates(filter: {team: {id: {eq: $ref}}}) { nodes { id } } }`, f.pID, f.pState)
			f.linearRef(t, "projects of P", `query($ref: ID) { projects(filter: {accessibleTeams: {some: {id: {eq: $ref}}}}) { nodes { id } } }`, f.pID, f.pMilestone)
			f.gqlRef(t, "/graphql", "webhook", `query($ref: String!) { webhook(id: $ref) { id team { id } } }`, f.pWebhook, []pUser{f.admin}, f.pID)
			// Failed deliveries hold the receiver's answer: admins only.
			failures := `query($ref: String!) { webhook(id: $ref) { id failures { id responseOrError } } }`
			f.writeRef(t, "/graphql", "webhook failures", failures, func(r string) map[string]any { return map[string]any{"ref": r} }, f.pWebhook, "FORBIDDEN")
			if a := f.linear(t, f.m, failures, map[string]any{"ref": f.pWebhook}); a.code() != "FORBIDDEN" {
				t.Errorf("M reads webhook failures: %s", a.raw)
			}
			if a := f.linear(t, f.admin, failures, map[string]any{"ref": f.pWebhook}); len(a.Errors) > 0 || !strings.Contains(a.raw, f.pWebhook) {
				t.Errorf("admin reads webhook failures: %s", a.raw)
			}
			for _, u := range []pUser{f.o, f.m} {
				a := f.linear(t, u, `{ webhooks { nodes { id team { id } } } }`, nil)
				if a.code() != "FORBIDDEN" {
					t.Errorf("%s lists webhooks: %s", u.name, a.raw)
				}
			}
		}},
	{name: "linear counts", covers: lin("Organization.createdIssueCount", "User.createdIssueCount", "User.assignedIssues", "Query.user", "Query.organization"),
		run: func(t *testing.T, f *privacyFix) {
			var team struct {
				Team struct{ IssueCount int } `json:"team"`
			}
			q := `query($id: String!) { team(id: $id) { issueCount } }`
			for _, u := range []pUser{f.o, f.m, f.admin} {
				a := f.linear(t, u, q, map[string]any{"id": f.wID})
				if err := json.Unmarshal([]byte(a.raw), &struct{ Data any }{&team}); err != nil || team.Team.IssueCount != 2 {
					t.Errorf("%s: W's issueCount: %s", u.name, a.raw)
				}
			}
			type counts struct {
				Organization struct{ CreatedIssueCount int }
				User         struct {
					CreatedIssueCount int
					AssignedIssues    struct{ Nodes []struct{ ID string } }
				}
			}
			q = `query($u: String!) { organization { createdIssueCount } user(id: $u) { createdIssueCount assignedIssues { nodes { id } } } }`
			for _, c := range []struct {
				u                 pUser
				created, assigned int
			}{{f.o, 2, 0}, {f.m, 4, 1}, {f.admin, 4, 1}} {
				var out counts
				a := f.linear(t, c.u, q, map[string]any{"u": f.m.id})
				if err := json.Unmarshal([]byte(a.raw), &struct{ Data any }{&out}); err != nil || len(a.Errors) > 0 {
					t.Fatalf("counts: %s", a.raw)
				}
				// The Owner created every issue; M is assigned P's sub-issue.
				var owner counts
				_ = json.Unmarshal([]byte(f.linear(t, c.u, q, map[string]any{"u": f.owner.id}).raw), &struct{ Data any }{&owner})
				if out.Organization.CreatedIssueCount != c.created || owner.User.CreatedIssueCount != c.created ||
					len(out.User.AssignedIssues.Nodes) != c.assigned {
					t.Errorf("%s counts: organization %d, owner %d, M assigned %d; want %d, %d, %d", c.u.name,
						out.Organization.CreatedIssueCount, owner.User.CreatedIssueCount, len(out.User.AssignedIssues.Nodes), c.created, c.created, c.assigned)
				}
				if c.u.id == f.o.id {
					f.noLeak(t, "O's counts", a.raw)
				}
			}
		}},
	{name: "mcp", covers: cat(tools("list_projects", "list_states", "list_milestones", "search_issues", "get_issue", "list_comments",
		"create_issue", "update_issue", "add_comment", "create_milestone", "update_milestone"), []string{"route:/mcp"}),
		run: func(t *testing.T, f *privacyFix) {
			arg := func(name string, fixed ...any) func(string) map[string]any {
				return func(r string) map[string]any {
					m := map[string]any{name: r}
					for i := 0; i+1 < len(fixed); i += 2 {
						m[fixed[i].(string)] = fixed[i+1]
					}
					return m
				}
			}
			for _, ref := range []string{"ZEPHYR", "ZEPHOLD"} {
				f.toolRef(t, "list_states "+ref, "list_states", arg("project"), ref, true, "Zephyr Quietude")
				f.toolRef(t, "list_milestones "+ref, "list_milestones", arg("project"), ref, true, "Zephyr Obsidian")
				f.toolRef(t, "search_issues in "+ref, "search_issues", arg("project"), ref, true, "ZEPHYR-1")
				f.toolRef(t, "create_issue in "+ref, "create_issue", arg("project", "title", "x"), ref, false)
				f.toolRef(t, "create_milestone in "+ref, "create_milestone", arg("project", "name", "x"), ref, false)
				f.toolRef(t, "update_milestone in "+ref, "update_milestone", arg("project", "milestone", "Obsidian", "name", "x"), ref, false)
			}
			for _, ref := range []string{"ZEPHYR-1", "ZEPHOLD-1", f.pIssue, "ZEPHYR-2", f.pSub} {
				f.toolRef(t, "get_issue "+ref, "get_issue", arg("issue"), ref, true, "Zephyr")
				sub := ref == "ZEPHYR-2" || ref == f.pSub
				note := map[bool]string{false: "Zephyr note", true: "Zephyr sub note"}[sub]
				f.toolRef(t, "list_comments "+ref, "list_comments", arg("issue"), ref, true, note)
				// The sub-issue has no sub-issues: only O's answer is compared.
				f.toolRef(t, "search_issues under "+ref, "search_issues", arg("parent"), ref, !sub, "ZEPHYR-2")
				f.toolRef(t, "update_issue "+ref, "update_issue", arg("issue", "title", "x"), ref, false)
				f.toolRef(t, "add_comment "+ref, "add_comment", arg("issue", "body", "x"), ref, false)
				f.toolRef(t, "create_issue under "+ref, "create_issue", arg("parent", "title", "x"), ref, false)
				f.toolRef(t, "update_issue under "+ref, "update_issue", arg("parent", "issue", "WRK-1"), ref, false)
			}
			f.toolRef(t, "get_issue by its identifier in P", "get_issue", arg("issue"), f.movedFormer, true, "Relocated task")
			f.toolRef(t, "search_issues in P's state", "search_issues", func(r string) map[string]any {
				return map[string]any{"state": []string{r}}
			}, "Zephyr Quietude", true, "ZEPHYR-1")
			f.toolRef(t, "search_issues in P's milestone", "search_issues", arg("milestone"), f.pMilestone, true, "ZEPHYR-1")
			f.toolRef(t, "update_issue into P's state", "update_issue", arg("state", "issue", "WRK-1"), "Zephyr Quietude", false)
			f.toolRef(t, "update_issue into P's milestone", "update_issue", arg("milestone", "issue", "WRK-1"), f.pMilestone, false)
			f.toolRef(t, "create_issue with P's milestone", "create_issue", arg("milestone", "project", "WRK", "title", "x"), f.pMilestone, false)

			// A search by the moved issue's identifier in P finds it only for
			// those who see P.
			f.sameAsMissing(t, "search_issues by the moved issue's identifier in P", func(r string) string {
				text, _ := f.tool(t, f.o, "search_issues", map[string]any{"query": r})
				return text
			}, f.movedFormer, missingFor(f.movedFormer))
			for _, u := range []pUser{f.m, f.admin} {
				text, _ := f.tool(t, u, "search_issues", map[string]any{"query": f.movedFormer})
				has(t, "search_issues by the moved issue's identifier in P as "+u.name, text, f.wMovedIdent)
			}

			// Lists and searches: nothing of P for O, P for M and the Admin.
			for _, c := range []struct {
				tool string
				args map[string]any
				want string
			}{
				{"list_projects", map[string]any{"includeArchived": true}, "ZEPHYR"},
				{"search_issues", nil, "ZEPHYR-1"},
				{"search_issues", map[string]any{"query": "Zephyr"}, "ZEPHYR-1"},
				{"search_issues", map[string]any{"query": "ZEPHYR-1"}, "ZEPHYR-1"},
				{"get_issue", map[string]any{"issue": f.wMovedIdent}, "Relocated task"},
				{"get_issue", map[string]any{"issue": "WRK-1"}, "Open work item"},
			} {
				text, isErr := f.tool(t, f.o, c.tool, c.args)
				if isErr {
					t.Errorf("%s %v as O: %s", c.tool, c.args, text)
				}
				asked := ""
				if q, ok := c.args["query"].(string); ok {
					asked = q
				}
				f.noLeak(t, fmt.Sprintf("%s %v", c.tool, c.args), text, asked)
				for _, u := range []pUser{f.m, f.admin} {
					text, isErr := f.tool(t, u, c.tool, c.args)
					if isErr {
						t.Errorf("%s %v as %s: %s", c.tool, c.args, u.name, text)
					}
					has(t, fmt.Sprintf("%s %v as %s", c.tool, c.args, u.name), text, c.want)
				}
			}
		}},

	{name: "files", covers: []string{"route:GET /api/attachments/{id}/{name}", "route:POST /api/attachments"},
		run: func(t *testing.T, f *privacyFix) {
			for _, key := range []bool{false, true} {
				f.sameAsMissing(t, fmt.Sprintf("download (API key %v)", key), func(r string) string {
					code, body := f.download(t, f.o, r, pAttachmentName, key)
					return fmt.Sprintf("%d %s", code, body)
				}, f.pAttachment, missingFor(f.pAttachment))
				for _, u := range []pUser{f.m, f.admin} {
					if code, body := f.download(t, u, f.pAttachment, pAttachmentName, key); code != http.StatusOK || body != "Zephyr file body" {
						t.Errorf("%s downloads P's file: %d %s", u.name, code, body)
					}
				}
				if code, body := f.download(t, f.o, f.wAttachment, wAttachmentName, key); code != http.StatusOK || body != "open file body" {
					t.Errorf("O downloads W's file: %d %s", code, body)
				}
			}
			f.sameAsMissing(t, "upload into P's issue", func(r string) string {
				code, body := f.uploadRaw(t, f.o, r, "x.txt", "x")
				return fmt.Sprintf("%d %s", code, body)
			}, f.pIssue, missingFor(f.pIssue))
			if code, body := f.uploadRaw(t, f.m, f.pIssue, "x.txt", "x"); code != http.StatusCreated {
				t.Errorf("M uploads into P's issue: %d %s", code, body)
			}
		}},

	{name: "webhooks", run: func(t *testing.T, f *privacyFix) {
		// The workspace hook gets W's events, the moved issue's too, and
		// nothing of P; P's hook gets P's.
		deadline := time.Now().Add(15 * time.Second)
		for {
			all, p := strings.Join(f.hooks.got("/all"), "\n"), strings.Join(f.hooks.got("/p"), "\n")
			if strings.Contains(all, f.wComment) && strings.Contains(all, f.wMoved) && strings.Contains(p, f.pComment) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("deliveries within 15s:\nall: %s\np: %s", cut(all), cut(p))
			}
			time.Sleep(50 * time.Millisecond)
		}
		for _, b := range f.hooks.got("/all") {
			f.noLeak(t, "workspace webhook", b)
		}
	}},

	// Writes after the reads: a write that ignores what it names succeeds.
	{name: "native writes", covers: nat("Mutation.createIssue", "Mutation.updateIssue", "Mutation.moveIssue", "Mutation.deleteIssue",
		"Mutation.createComment", "Mutation.updateComment", "Mutation.deleteComment", "Mutation.deleteAttachment",
		"Mutation.createMilestone", "Mutation.updateMilestone", "Mutation.reorderMilestones", "Mutation.deleteMilestone",
		"Mutation.createState", "Mutation.updateState", "Mutation.reorderStates", "Mutation.deleteState",
		"Mutation.updateProject", "Mutation.archiveProject", "Mutation.unarchiveProject", "Mutation.deleteProject",
		"Mutation.addProjectMember", "Mutation.removeProjectMember",
		"Mutation.markInboxRead", "Mutation.markInboxUnread", "Mutation.subscribeToIssue", "Mutation.unsubscribeFromIssue",
		"Mutation.createWebhook", "Mutation.updateWebhook", "Mutation.deleteWebhook", "Mutation.rotateWebhookSecret", "Mutation.testWebhook"),
		run: func(t *testing.T, f *privacyFix) {
			one := func(name string) func(string) map[string]any {
				return func(r string) map[string]any { return map[string]any{name: r} }
			}
			in := func(fields map[string]any, key string) func(string) map[string]any {
				return func(r string) map[string]any {
					m := maps.Clone(fields)
					m[key] = r
					return map[string]any{"in": m}
				}
			}
			const nf, forbidden = "NOT_FOUND", "FORBIDDEN"
			for _, c := range []struct {
				name, query string
				vars        func(string) map[string]any
				ref, code   string
			}{
				{"createIssue in P", `mutation($in: CreateIssueInput!) { createIssue(input: $in) { id } }`,
					in(map[string]any{"title": "x"}, "projectId"), f.pID, nf},
				{"createIssue under P's issue", `mutation($in: CreateIssueInput!) { createIssue(input: $in) { id } }`,
					in(map[string]any{"title": "x"}, "parentId"), f.pIssue, nf},
				{"createIssue with P's state", `mutation($in: CreateIssueInput!) { createIssue(input: $in) { id } }`,
					in(map[string]any{"title": "x", "projectId": f.wID}, "stateId"), f.pState, nf},
				{"createIssue with P's milestone", `mutation($in: CreateIssueInput!) { createIssue(input: $in) { id } }`,
					in(map[string]any{"title": "x", "projectId": f.wID}, "milestoneId"), f.pMilestone, nf},
				{"updateIssue of P", `mutation($ref: ID!) { updateIssue(id: $ref, input: {title: "x"}) { id } }`, one("ref"), f.pIssue, nf},
				{"updateIssue into P's state", `mutation($ref: ID) { updateIssue(id: "` + f.wIssue + `", input: {stateId: $ref}) { id } }`,
					one("ref"), f.pState, nf},
				{"updateIssue under P's issue", `mutation($ref: ID) { updateIssue(id: "` + f.wIssue + `", input: {parentId: $ref}) { id } }`,
					one("ref"), f.pIssue, nf},
				{"updateIssue into P's milestone", `mutation($ref: ID) { updateIssue(id: "` + f.wIssue + `", input: {milestoneId: $ref}) { id } }`,
					one("ref"), f.pMilestone, nf},
				{"moveIssue of P", `mutation($ref: ID!) { moveIssue(id: $ref, projectId: "` + f.wID + `") { id } }`, one("ref"), f.pIssue, nf},
				{"moveIssue into P", `mutation($ref: ID!) { moveIssue(id: "` + f.wIssue + `", projectId: $ref) { id } }`, one("ref"), f.pID, nf},
				{"deleteIssue", `mutation($ref: ID!) { deleteIssue(id: $ref) }`, one("ref"), f.pIssue, nf},
				{"createComment", `mutation($ref: ID!) { createComment(issueId: $ref, body: "x") { id } }`, one("ref"), f.pIssue, nf},
				{"updateComment", `mutation($ref: ID!) { updateComment(id: $ref, body: "x") { id } }`, one("ref"), f.pComment, nf},
				{"deleteComment", `mutation($ref: ID!) { deleteComment(id: $ref) }`, one("ref"), f.pComment, nf},
				{"deleteAttachment", `mutation($ref: ID!) { deleteAttachment(id: $ref) }`, one("ref"), f.pAttachment, nf},
				{"createMilestone", `mutation($ref: ID!) { createMilestone(projectId: $ref, input: {name: "x"}) { id } }`, one("ref"), f.pID, nf},
				{"updateMilestone", `mutation($ref: ID!) { updateMilestone(id: $ref, input: {name: "x"}) { id } }`, one("ref"), f.pMilestone, nf},
				{"reorderMilestones", `mutation($ref: ID!) { reorderMilestones(projectId: $ref, milestoneIds: []) { id } }`, one("ref"), f.pID, nf},
				{"deleteMilestone", `mutation($ref: ID!) { deleteMilestone(id: $ref) }`, one("ref"), f.pMilestone, nf},
				{"createState", `mutation($ref: ID!) { createState(projectId: $ref, input: {name: "x", type: STARTED, color: "#111111"}) { id } }`,
					one("ref"), f.pID, forbidden},
				{"updateState", `mutation($ref: ID!) { updateState(id: $ref, input: {name: "x"}) { id } }`, one("ref"), f.pState, forbidden},
				{"reorderStates", `mutation($ref: ID!) { reorderStates(projectId: $ref, stateIds: []) { id } }`, one("ref"), f.pID, forbidden},
				{"deleteState", `mutation($ref: ID!) { deleteState(id: $ref) }`, one("ref"), f.pState, forbidden},
				{"updateProject", `mutation($ref: ID!) { updateProject(id: $ref, input: {name: "x"}) { id } }`, one("ref"), f.pID, forbidden},
				{"archiveProject", `mutation($ref: ID!) { archiveProject(id: $ref) { id } }`, one("ref"), f.pID, forbidden},
				{"unarchiveProject", `mutation($ref: ID!) { unarchiveProject(id: $ref) { id } }`, one("ref"), f.pID, forbidden},
				{"deleteProject", `mutation($ref: ID!) { deleteProject(id: $ref, confirmKey: "X") }`, one("ref"), f.pID, forbidden},
				{"addProjectMember (join)", `mutation($ref: ID!) { addProjectMember(projectId: $ref, userId: "` + f.o.id + `") { id } }`,
					one("ref"), f.pID, nf},
				{"removeProjectMember", `mutation($ref: ID!) { removeProjectMember(projectId: $ref, userId: "` + f.m.id + `") { id } }`,
					one("ref"), f.pID, nf},
				{"markInboxRead", `mutation($ref: ID!) { markInboxRead(issueId: $ref) }`, one("ref"), f.pIssue, ""},
				{"markInboxUnread", `mutation($ref: ID!) { markInboxUnread(issueId: $ref) }`, one("ref"), f.pIssue, ""},
				{"subscribeToIssue", `mutation($ref: ID!) { subscribeToIssue(issueId: $ref) { id } }`, one("ref"), f.pIssue, nf},
				{"unsubscribeFromIssue", `mutation($ref: ID!) { unsubscribeFromIssue(issueId: $ref) { id } }`, one("ref"), f.pIssue, nf},
				{"createWebhook for P", `mutation($ref: ID) { createWebhook(input: {url: "https://example.com/h", projectId: $ref, resources: [ISSUE]}) { id } }`,
					one("ref"), f.pID, forbidden},
				{"updateWebhook", `mutation($ref: ID!) { updateWebhook(id: $ref, input: {name: "x"}) { id } }`, one("ref"), f.pWebhook, forbidden},
				{"deleteWebhook", `mutation($ref: ID!) { deleteWebhook(id: $ref) }`, one("ref"), f.pWebhook, forbidden},
				{"rotateWebhookSecret", `mutation($ref: ID!) { rotateWebhookSecret(id: $ref) { id } }`, one("ref"), f.pWebhook, forbidden},
				{"testWebhook", `mutation($ref: ID!) { testWebhook(id: $ref) { id } }`, one("ref"), f.pWebhook, forbidden},
			} {
				f.writeRef(t, "/api/graphql", c.name, c.query, c.vars, c.ref, c.code)
			}
			// P's file named in a write is skipped like a missing one (only
			// the writer's own pending uploads join): it stays on P's issue.
			for _, q := range []string{
				`mutation($ref: ID!) { createIssue(input: {projectId: "` + f.wID + `", title: "x", attachmentIds: [$ref]}) { id attachments { id } } }`,
				`mutation($ref: ID!) { createComment(issueId: "` + f.wIssue + `", body: "x", attachmentIds: [$ref]) { id issue { attachments { id } } } }`,
			} {
				for _, ref := range []string{f.pAttachment, missingFor(f.pAttachment)} {
					a := f.native(t, f.o, q, map[string]any{"ref": ref})
					if len(a.Errors) > 0 {
						t.Errorf("write with a file: %s", a.raw)
					}
					f.noLeak(t, "write with P's file", a.raw, ref)
				}
			}
			var on string
			if err := f.pool.QueryRow(context.Background(), `SELECT issue_id::text FROM attachments WHERE id = $1`, f.pAttachment).Scan(&on); err != nil || on != f.pIssue {
				t.Errorf("P's file is on %q (%v), want P's issue", on, err)
			}
		}},

	{name: "linear writes", covers: lin("Mutation.issueCreate", "Mutation.issueUpdate", "Mutation.issueDelete", "Mutation.commentCreate",
		"Mutation.commentUpdate", "Mutation.commentDelete", "Mutation.projectCreate", "Mutation.projectUpdate", "Mutation.projectDelete",
		"Mutation.issueLabelCreate", "Mutation.webhookCreate", "Mutation.webhookUpdate", "Mutation.webhookDelete", "Mutation.webhookRotateSecret"),
		run: func(t *testing.T, f *privacyFix) {
			one := func(r string) map[string]any { return map[string]any{"ref": r} }
			const nf, forbidden = "NOT_FOUND", "FORBIDDEN"
			for _, c := range []struct{ name, query, ref, code string }{
				{"issueCreate in P", `mutation($ref: String!) { issueCreate(input: {teamId: $ref, title: "x"}) { success } }`, f.pID, nf},
				{"issueCreate in P by key", `mutation($ref: String!) { issueCreate(input: {teamId: $ref, title: "x"}) { success } }`, "ZEPHYR", nf},
				{"issueCreate with P's state", `mutation($ref: String) { issueCreate(input: {teamId: "WRK", title: "x", stateId: $ref}) { success } }`, f.pState, nf},
				{"issueCreate under P's issue", `mutation($ref: String) { issueCreate(input: {teamId: "WRK", title: "x", parentId: $ref}) { success } }`, f.pIssue, nf},
				{"issueCreate in P's project", `mutation($ref: String) { issueCreate(input: {teamId: "WRK", title: "x", projectId: $ref}) { success } }`, f.pMilestone, nf},
				{"issueUpdate of P", `mutation($ref: String!) { issueUpdate(id: $ref, input: {title: "x"}) { success } }`, f.pIssue, nf},
				{"issueUpdate of P by identifier", `mutation($ref: String!) { issueUpdate(id: $ref, input: {title: "x"}) { success } }`, "ZEPHYR-1", nf},
				{"issueUpdate into P's state", `mutation($ref: String) { issueUpdate(id: "WRK-1", input: {stateId: $ref}) { success } }`, f.pState, nf},
				{"issueUpdate under P's issue", `mutation($ref: String) { issueUpdate(id: "WRK-1", input: {parentId: $ref}) { success } }`, f.pIssue, nf},
				{"issueUpdate into P's project", `mutation($ref: String) { issueUpdate(id: "WRK-1", input: {projectId: $ref}) { success } }`, f.pMilestone, nf},
				{"issueDelete", `mutation($ref: String!) { issueDelete(id: $ref) { success } }`, f.pIssue, nf},
				{"commentCreate", `mutation($ref: String) { commentCreate(input: {issueId: $ref, body: "x"}) { success } }`, f.pIssue, nf},
				{"commentUpdate", `mutation($ref: String!) { commentUpdate(id: $ref, input: {body: "x"}) { success } }`, f.pComment, nf},
				{"commentDelete", `mutation($ref: String!) { commentDelete(id: $ref) { success } }`, f.pComment, nf},
				{"projectCreate in P", `mutation($ref: String!) { projectCreate(input: {name: "x", teamIds: [$ref]}) { success } }`, f.pID, nf},
				{"projectUpdate", `mutation($ref: String!) { projectUpdate(id: $ref, input: {name: "x"}) { success } }`, f.pMilestone, nf},
				{"projectDelete", `mutation($ref: String!) { projectDelete(id: $ref) { success } }`, f.pMilestone, nf},
				{"issueLabelCreate in P", `mutation($ref: String) { issueLabelCreate(input: {name: "x", teamId: $ref}) { success } }`, f.pID, ""},
				{"webhookCreate for P", `mutation($ref: String) { webhookCreate(input: {url: "https://example.com/h", resourceTypes: ["Issue"], teamId: $ref}) { success } }`, f.pID, forbidden},
				{"webhookUpdate", `mutation($ref: String!) { webhookUpdate(id: $ref, input: {label: "x"}) { success } }`, f.pWebhook, forbidden},
				{"webhookDelete", `mutation($ref: String!) { webhookDelete(id: $ref) { success } }`, f.pWebhook, forbidden},
				{"webhookRotateSecret", `mutation($ref: String!) { webhookRotateSecret(id: $ref) { success } }`, f.pWebhook, forbidden},
			} {
				f.writeRef(t, "/graphql", c.name, c.query, one, c.ref, c.code)
			}
		}},

	// Last: it adds comments.
	{name: "live events", covers: []string{"route:GET /api/events"},
		run: func(t *testing.T, f *privacyFix) {
			o, m := f.stream(t, f.o), f.stream(t, f.m)
			var c struct {
				ID string `json:"id"`
			}
			unread := func() int {
				var n int
				f.okInto(t, f.o, `{ inboxUnreadCount }`, nil, &n, "inboxUnreadCount")
				return n
			}
			oNotes := func() int {
				var n int
				if err := f.pool.QueryRow(context.Background(), `SELECT count(*) FROM notifications WHERE user_id = $1`, f.o.id).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			// O still follows P's issue: the subscription row is kept, inert.
			var subscribed bool
			if err := f.pool.QueryRow(context.Background(), `SELECT subscribed FROM issue_subscriptions WHERE issue_id = $1 AND user_id = $2`,
				f.pIssue, f.o.id).Scan(&subscribed); err != nil || !subscribed {
				t.Fatalf("O's subscription to P's issue: %v %v", subscribed, err)
			}
			before, notesBefore := unread(), oNotes()

			// In P: M comments on the issue O still follows (inert), creates
			// an issue and updates it.
			f.okInto(t, f.m, `mutation($i: ID!) { createComment(issueId: $i, body: "Zephyr live note") { id } }`, map[string]any{"i": f.pIssue}, &c, "createComment")
			pLive := c.ID
			f.okInto(t, f.m, `mutation($p: ID!) { createIssue(input: {projectId: $p, title: "Zephyr live issue"}) { id } }`, map[string]any{"p": f.pID}, &c, "createIssue")
			pLiveIssue := c.ID
			f.okInto(t, f.m, `mutation($i: ID!) { updateIssue(id: $i, input: {title: "Zephyr live issue renamed", priority: 2}) { id } }`,
				map[string]any{"i": pLiveIssue}, &c, "updateIssue")
			f.secrets = append(f.secrets, pLive, pLiveIssue)
			if got, notes := unread(), oNotes(); got != before || notes != notesBefore {
				t.Errorf("after P's changes O has %d unread (was %d), %d notifications (was %d)", got, before, notes, notesBefore)
			}

			// Then W: O's stream gets it, and nothing of P before it.
			f.okInto(t, f.owner, `mutation($i: ID!) { createComment(issueId: $i, body: "Open live note") { id } }`, map[string]any{"i": f.wIssue}, &c, "createComment")
			wLive := c.ID
			f.noLeak(t, "O's event stream", o.until(t, wLive))
			has(t, "M's event stream", m.until(t, wLive), pLive, pLiveIssue)
		}},
}

// filledLeaf returns the first leaf of v that is not null, 0 or empty, or "".
func filledLeaf(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case map[string]any:
		for k, e := range x {
			if k == "__typename" {
				continue
			}
			if l := filledLeaf(e); l != "" {
				return k + "." + l
			}
		}
		return ""
	case []any:
		for _, e := range x {
			if l := filledLeaf(e); l != "" {
				return l
			}
		}
		return ""
	case float64:
		if x == 0 {
			return ""
		}
	}
	return fmt.Sprint(v)
}

// eventStream is an open /api/events stream; lines collects what it got.
type eventStream struct {
	mu    sync.Mutex
	lines strings.Builder
}

func (f *privacyFix) stream(t *testing.T, u pUser) *eventStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+f.addr+"/api/events", nil)
	req.AddCookie(&http.Cookie{Name: authn.CookieName, Value: u.token})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("events: %d", resp.StatusCode)
	}
	r := bufio.NewReader(resp.Body)
	if line, err := r.ReadString('\n'); err != nil || line != "event: hello\n" {
		t.Fatalf("first line %q %v", line, err)
	}
	s := &eventStream{}
	go func() {
		defer func() { _ = resp.Body.Close() }()
		for {
			line, err := r.ReadString('\n')
			s.mu.Lock()
			s.lines.WriteString(line)
			s.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return s
}

// until waits for s to get a line with marker and returns all it got.
func (s *eventStream) until(t *testing.T, marker string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		s.mu.Lock()
		got := s.lines.String()
		s.mu.Unlock()
		if strings.Contains(got, marker) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %s in the stream within 10s:\n%s", marker, cut(got))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestPrivacyMatrix(t *testing.T) {
	f := newPrivacyFix(t)
	// The scan finds P in what M reads, and ids inside cursors.
	if got := f.leaks(f.native(t, f.m, `query($id: String!) { project(id: $id) { name } }`, map[string]any{"id": f.pID}).raw); len(got) == 0 {
		t.Fatal("the scan finds nothing of P in M's answer")
	}
	id := uuid.MustParse(f.pIssue)
	if got := f.leaks(`{"cursor":"` + base64.RawURLEncoding.EncodeToString(id[:]) + `"}`); !slices.Contains(got, f.pIssue) {
		t.Fatalf("the scan misses an id in a cursor: %v", got)
	}
	// An empty asked ref masks nothing.
	if got := f.leaks(`{"name":"Zephyr"}`, ""); !slices.Contains(got, "Zephyr") {
		t.Fatalf("the scan misses P when the caller asked nothing: %v", got)
	}
	for _, p := range privacyProbes {
		t.Run(p.name, func(t *testing.T) { p.run(t, f) })
	}
}
