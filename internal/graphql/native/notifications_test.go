package native_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/authn"
	"github.com/askuksov/yalkos/internal/domain/notification"
	"github.com/askuksov/yalkos/internal/graphql/native"
)

type gqlInboxItem struct {
	Issue struct {
		ID         string `json:"id"`
		Identifier string `json:"identifier"`
	} `json:"issue"`
	Latest struct {
		ID        string  `json:"id"`
		Kind      string  `json:"kind"`
		Via       *string `json:"via"`
		FromState *string `json:"fromState"`
		ToState   *string `json:"toState"`
		Excerpt   *string `json:"excerpt"`
		DueDate   *string `json:"dueDate"`
		CreatedAt string  `json:"createdAt"`
		ReadAt    *string `json:"readAt"`
		Actor     *struct {
			ID string `json:"id"`
		} `json:"actor"`
	} `json:"latest"`
	UnreadCount int `json:"unreadCount"`
	Count       int `json:"count"`
}

type gqlInbox struct {
	Nodes    []gqlInboxItem `json:"nodes"`
	PageInfo struct {
		HasNextPage bool    `json:"hasNextPage"`
		EndCursor   *string `json:"endCursor"`
	} `json:"pageInfo"`
}

const inboxFields = `nodes { issue { id identifier } latest { id kind via fromState toState excerpt dueDate createdAt readAt actor { id } } unreadCount count }
	pageInfo { hasNextPage endCursor }`

func inbox(t *testing.T, c *client, vars map[string]any) gqlInbox {
	t.Helper()
	var in gqlInbox
	c.do(`query($first: Int, $after: String, $unread: Boolean) { inbox(first: $first, after: $after, unreadOnly: $unread) { `+inboxFields+` } }`, vars).
		decode(t, "inbox", &in)
	return in
}

func inboxUnread(t *testing.T, c *client) int {
	t.Helper()
	var n int
	c.do(`{ inboxUnreadCount }`, nil).decode(t, "inboxUnreadCount", &n)
	return n
}

var notifyBase = time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)

// notify stores a notification for user at notifyBase+offset seconds.
func notify(t *testing.T, s server, user, issueID, kind, data string, offset int) {
	t.Helper()
	if _, err := s.pool.Exec(context.Background(), `INSERT INTO notifications (user_id, issue_id, kind, actor_id, via, data, created_at)
		VALUES ($1, $2, $3, CASE WHEN $3 IN ('due_soon', 'overdue') THEN NULL ELSE $1::uuid END, 'mcp', $4::jsonb, $5)`,
		user, issueID, kind, data, notifyBase.Add(time.Duration(offset)*time.Second)); err != nil {
		t.Fatal(err)
	}
}

func TestNativeInbox(t *testing.T) {
	s := newServer(t)
	owner := ownerBrowser(t, s)
	viewer := userBrowser(t, s, owner, "MEMBER")
	vid := viewerID(t, viewer)
	p := createProject(t, owner, "YLK", "Yalkos")
	x := createIssue(t, owner, map[string]any{"projectId": p.ID, "title": "x"})
	y := createIssue(t, owner, map[string]any{"projectId": p.ID, "title": "y"})
	notify(t, s, vid, x.ID, "assigned", `{}`, 0)
	notify(t, s, vid, x.ID, "comment", `{"excerpt":"look at this"}`, 1)
	notify(t, s, vid, x.ID, "state", `{"from":"Todo","to":"Done"}`, 2)
	notify(t, s, vid, y.ID, "overdue", `{"due":"2026-01-31"}`, 3)

	in := inbox(t, viewer, nil)
	if len(in.Nodes) != 2 || in.Nodes[0].Issue.ID != y.ID || in.Nodes[1].Issue.ID != x.ID || in.PageInfo.HasNextPage {
		t.Fatalf("inbox = %+v, want [y x]", in)
	}
	gy, gx := in.Nodes[0], in.Nodes[1]
	if gy.Latest.Kind != "OVERDUE" || gy.Latest.DueDate == nil || *gy.Latest.DueDate != "2026-01-31" || gy.Latest.Actor != nil || gy.Issue.Identifier != "YLK-2" {
		t.Errorf("y = %+v", gy)
	}
	if gx.Count != 3 || gx.UnreadCount != 3 || gx.Latest.Kind != "STATE" || gx.Latest.FromState == nil || *gx.Latest.FromState != "Todo" ||
		*gx.Latest.ToState != "Done" || gx.Latest.Via == nil || *gx.Latest.Via != "mcp" || gx.Latest.Actor == nil || gx.Latest.Actor.ID != vid ||
		gx.Latest.ReadAt != nil || gx.Latest.CreatedAt == "" {
		t.Errorf("x = %+v", gx)
	}
	if got := inboxUnread(t, viewer); got != 2 {
		t.Errorf("inboxUnreadCount = %d, want 2", got)
	}

	// Read, unread, read all.
	var ok bool
	viewer.do(`mutation($i: ID!) { markInboxRead(issueId: $i) }`, map[string]any{"i": x.ID}).decode(t, "markInboxRead", &ok)
	if in = inbox(t, viewer, nil); !ok || in.Nodes[1].UnreadCount != 0 || in.Nodes[1].Count != 3 || in.Nodes[1].Latest.ReadAt == nil || inboxUnread(t, viewer) != 1 {
		t.Errorf("after read: %+v, unread %d", in.Nodes[1], inboxUnread(t, viewer))
	}
	if got := inbox(t, viewer, map[string]any{"unread": true}); len(got.Nodes) != 1 || got.Nodes[0].Issue.ID != y.ID {
		t.Errorf("unreadOnly = %+v, want [y]", got)
	}
	viewer.do(`mutation($i: ID!) { markInboxUnread(issueId: $i) }`, map[string]any{"i": x.ID}).decode(t, "markInboxUnread", &ok)
	if in = inbox(t, viewer, nil); !ok || in.Nodes[1].UnreadCount != 1 || in.Nodes[1].Latest.ReadAt != nil || inboxUnread(t, viewer) != 2 {
		t.Errorf("after unread: %+v, unread %d", in.Nodes[1], inboxUnread(t, viewer))
	}
	viewer.do(`mutation { markAllInboxRead }`, nil).decode(t, "markAllInboxRead", &ok)
	if !ok || inboxUnread(t, viewer) != 0 {
		t.Errorf("after read all: ok %v, unread %d", ok, inboxUnread(t, viewer))
	}

	// Only the viewer's own inbox is visible and changeable.
	if got := inbox(t, owner, nil); len(got.Nodes) != 0 || inboxUnread(t, owner) != 0 {
		t.Errorf("owner sees %+v, want an empty inbox", got)
	}

	// A deleted issue leaves the inbox.
	if _, err := s.pool.Exec(context.Background(), `UPDATE issues SET deleted_at = now() WHERE id = $1`, x.ID); err != nil {
		t.Fatal(err)
	}
	if got := inbox(t, viewer, nil); len(got.Nodes) != 1 || got.Nodes[0].Issue.ID != y.ID {
		t.Errorf("after delete: %+v, want [y]", got)
	}

	if r := viewer.do(`mutation { markInboxRead(issueId: "nope") }`, nil); r.code() != "INVALID_INPUT" || r.field() != "issueId" {
		t.Errorf("bad id: %s", r.raw)
	}
}

func TestNativeInboxPages(t *testing.T) {
	s := newServer(t)
	owner := ownerBrowser(t, s)
	viewer := userBrowser(t, s, owner, "MEMBER")
	vid := viewerID(t, viewer)
	p := createProject(t, owner, "YLK", "Yalkos")
	for i := range 5 {
		is := createIssue(t, owner, map[string]any{"projectId": p.ID, "title": "t"})
		notify(t, s, vid, is.ID, "comment", `{}`, i)
	}
	first := inbox(t, viewer, map[string]any{"first": 3})
	if len(first.Nodes) != 3 || !first.PageInfo.HasNextPage || first.PageInfo.EndCursor == nil {
		t.Fatalf("first page = %+v", first)
	}
	second := inbox(t, viewer, map[string]any{"first": 3, "after": *first.PageInfo.EndCursor})
	if len(second.Nodes) != 2 || second.PageInfo.HasNextPage {
		t.Fatalf("second page = %+v", second)
	}
	if r := viewer.do(`{ inbox(first: 500) { nodes { count } } }`, nil); r.code() != "INVALID_INPUT" {
		t.Errorf("first 500: %s", r.raw)
	}
	if r := viewer.do(`{ inbox(after: "junk") { nodes { count } } }`, nil); r.code() != "INVALID_INPUT" {
		t.Errorf("bad cursor: %s", r.raw)
	}
}

// TestNativeInboxIssueDeletedMeanwhile: an issue deleted after the page was
// read leaves the page without failing it, and the cursors still work.
func TestNativeInboxIssueDeletedMeanwhile(t *testing.T) {
	s := newServer(t)
	owner := ownerBrowser(t, s)
	viewer := userBrowser(t, s, owner, "MEMBER")
	vid := viewerID(t, viewer)
	p := createProject(t, owner, "YLK", "Yalkos")
	var ids []string
	for i := range 3 {
		is := createIssue(t, owner, map[string]any{"projectId": p.ID, "title": "t"})
		notify(t, s, vid, is.ID, "comment", `{}`, i)
		ids = append(ids, is.ID)
	}
	// Newest first: ids[2] heads the first page.
	deleted := false
	native.SetAfterInboxPage(t, func() {
		if deleted {
			return
		}
		deleted = true
		if _, err := s.pool.Exec(context.Background(), `UPDATE issues SET deleted_at = now() WHERE id = $1`, ids[2]); err != nil {
			t.Error(err)
		}
	})
	first := inbox(t, viewer, map[string]any{"first": 1})
	if len(first.Nodes) != 0 || !first.PageInfo.HasNextPage || first.PageInfo.EndCursor == nil {
		t.Fatalf("first page = %+v, want no nodes and a next page", first)
	}
	second := inbox(t, viewer, map[string]any{"first": 5, "after": *first.PageInfo.EndCursor})
	if len(second.Nodes) != 2 || second.Nodes[0].Issue.ID != ids[1] || second.Nodes[1].Issue.ID != ids[0] || second.PageInfo.HasNextPage {
		t.Fatalf("second page = %+v, want [%s %s]", second, ids[1], ids[0])
	}
}

func TestNativeFollowUnfollow(t *testing.T) {
	s := newServer(t)
	owner := ownerBrowser(t, s)
	viewer := userBrowser(t, s, owner, "MEMBER")
	p := createProject(t, owner, "YLK", "Yalkos")
	x := createIssue(t, owner, map[string]any{"projectId": p.ID, "title": "x"})
	subscribed := func(c *client) bool {
		t.Helper()
		var i struct {
			ViewerSubscribed bool `json:"viewerSubscribed"`
		}
		c.do(`query($i: String!) { issue(id: $i) { viewerSubscribed } }`, map[string]any{"i": x.ID}).decode(t, "issue", &i)
		return i.ViewerSubscribed
	}
	var i struct {
		ID               string `json:"id"`
		ViewerSubscribed bool   `json:"viewerSubscribed"`
	}
	if subscribed(viewer) {
		t.Fatal("viewer follows a new issue")
	}
	viewer.do(`mutation($i: ID!) { subscribeToIssue(issueId: $i) { id viewerSubscribed } }`, map[string]any{"i": x.ID}).decode(t, "subscribeToIssue", &i)
	if i.ID != x.ID || !i.ViewerSubscribed || !subscribed(viewer) {
		t.Errorf("after subscribe: %+v", i)
	}
	if subscribed(owner) {
		t.Error("owner follows because the viewer did")
	}
	viewer.do(`mutation($i: ID!) { unsubscribeFromIssue(issueId: $i) { id viewerSubscribed } }`, map[string]any{"i": x.ID}).decode(t, "unsubscribeFromIssue", &i)
	if i.ViewerSubscribed || subscribed(viewer) {
		t.Errorf("after unsubscribe: %+v", i)
	}
	// Both in one request: the answer follows the change.
	var both struct {
		On  struct{ ViewerSubscribed bool } `json:"on"`
		Off struct{ ViewerSubscribed bool } `json:"off"`
	}
	r := viewer.do(`mutation($i: ID!) { on: subscribeToIssue(issueId: $i) { viewerSubscribed } off: unsubscribeFromIssue(issueId: $i) { viewerSubscribed } }`, map[string]any{"i": x.ID})
	r.decode(t, "on", &both.On)
	r.decode(t, "off", &both.Off)
	if !both.On.ViewerSubscribed || both.Off.ViewerSubscribed {
		t.Errorf("in one request: %+v", both)
	}

	if r := viewer.do(`mutation($i: ID!) { subscribeToIssue(issueId: $i) { id } }`, map[string]any{"i": uuid.NewString()}); r.code() != "NOT_FOUND" {
		t.Errorf("missing issue: %s", r.raw)
	}
	if r := viewer.do(`mutation { subscribeToIssue(issueId: "x") { id } }`, nil); r.code() != "INVALID_INPUT" {
		t.Errorf("bad id: %s", r.raw)
	}
}

func TestNativeNotificationSettings(t *testing.T) {
	s := newServer(t)
	owner := ownerBrowser(t, s)
	viewer := userBrowser(t, s, owner, "MEMBER")
	type pref struct {
		Category string `json:"category"`
		Target   string `json:"target"`
		Enabled  bool   `json:"enabled"`
	}
	read := func() (bool, map[[2]string]bool) {
		t.Helper()
		var st struct {
			EmailAvailable bool   `json:"emailAvailable"`
			Prefs          []pref `json:"prefs"`
		}
		viewer.do(`{ notificationSettings { emailAvailable prefs { category target enabled } } }`, nil).decode(t, "notificationSettings", &st)
		out := map[[2]string]bool{}
		for _, p := range st.Prefs {
			out[[2]string{p.Category, p.Target}] = p.Enabled
		}
		return st.EmailAvailable, out
	}
	set := func(c *client, category, target string, enabled bool) result {
		return c.do(`mutation($c: NotificationCategory!, $t: String!, $e: Boolean!) { setNotificationPref(category: $c, target: $t, enabled: $e) { category target enabled } }`,
			map[string]any{"c": category, "t": target, "e": enabled})
	}

	email, prefs := read()
	if email || len(prefs) != 10 || !prefs[[2]string{"COMMENTS", "inbox"}] || prefs[[2]string{"COMMENTS", "email"}] || !prefs[[2]string{"DUE_DATES", "email"}] {
		t.Fatalf("defaults: email %v, %v", email, prefs)
	}

	var p pref
	set(viewer, "COMMENTS", "email", true).decode(t, "setNotificationPref", &p)
	if p != (pref{"COMMENTS", "email", true}) {
		t.Errorf("set = %+v", p)
	}
	if _, prefs = read(); !prefs[[2]string{"COMMENTS", "email"}] {
		t.Error("the override is not in the settings")
	}

	// A channel of the viewer is a target; one of the owner is not.
	var own, foreign uuid.UUID
	insert := func(user string) uuid.UUID {
		var id uuid.UUID
		if err := s.pool.QueryRow(context.Background(), `INSERT INTO notification_channels (user_id, kind, name, config, created_at, updated_at)
			VALUES ($1, 'ntfy', 'phone', '{}', now(), now()) RETURNING id`, user).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	own, foreign = insert(viewerID(t, viewer)), insert(viewerID(t, owner))
	if _, prefs = read(); len(prefs) != 15 {
		t.Errorf("with a channel: %d prefs, want 15", len(prefs))
	}
	set(viewer, "STATES", own.String(), true).decode(t, "setNotificationPref", &p)
	if p.Target != own.String() || !p.Enabled {
		t.Errorf("channel pref = %+v", p)
	}
	for _, target := range []string{foreign.String(), "sms", ""} {
		if r := set(viewer, "STATES", target, true); r.code() != "INVALID_INPUT" || r.field() != "target" {
			t.Errorf("target %q: %s", target, r.raw)
		}
	}
	if r := set(viewer, "LIKES", "inbox", true); r.code() == "" {
		t.Errorf("unknown category accepted: %s", r.raw)
	}

	// The owner's settings are their own.
	var ownerSet struct {
		Prefs []pref `json:"prefs"`
	}
	owner.do(`{ notificationSettings { prefs { category target enabled } } }`, nil).decode(t, "notificationSettings", &ownerSet)
	for _, q := range ownerSet.Prefs {
		if q.Category == "COMMENTS" && q.Target == "email" && q.Enabled {
			t.Error("the viewer's preference shows in the owner's settings")
		}
	}
}

func TestNativeNotificationsUnauthenticated(t *testing.T) {
	s := newServer(t)
	_ = ownerBrowser(t, s)
	anon := s.browser(t)
	for name, q := range map[string]string{
		"inbox":            `{ inbox { nodes { count } } }`,
		"inboxUnreadCount": `{ inboxUnreadCount }`,
		"settings":         `{ notificationSettings { emailAvailable } }`,
		"markAll":          `mutation { markAllInboxRead }`,
		"markRead":         `mutation { markInboxRead(issueId: "` + uuid.NewString() + `") }`,
		"subscribe":        `mutation { subscribeToIssue(issueId: "` + uuid.NewString() + `") { id } }`,
		"setPref":          `mutation { setNotificationPref(category: COMMENTS, target: "inbox", enabled: false) { enabled } }`,
	} {
		if r := anon.do(q, nil); r.code() != "AUTHENTICATION_ERROR" {
			t.Errorf("%s: %s", name, r.raw)
		}
	}
}

type gqlChannel struct {
	ID            string  `json:"id"`
	Kind          string  `json:"kind"`
	Name          string  `json:"name"`
	Target        string  `json:"target"`
	LastSuccessAt *string `json:"lastSuccessAt"`
	LastErrorAt   *string `json:"lastErrorAt"`
	LastError     *string `json:"lastError"`
	CreatedAt     string  `json:"createdAt"`
}

const channelFields = `id kind name target lastSuccessAt lastErrorAt lastError createdAt`

func createChannel(c *client, in map[string]any) result {
	return c.do(`mutation($in: CreateNotificationChannelInput!) { createNotificationChannel(input: $in) { channel { `+channelFields+` } secret } }`,
		map[string]any{"in": in})
}

func listChannels(t *testing.T, c *client) []gqlChannel {
	t.Helper()
	var out []gqlChannel
	c.do(`{ notificationChannels { `+channelFields+` } }`, nil).decode(t, "notificationChannels", &out)
	return out
}

func TestNativeNotificationChannels(t *testing.T) {
	s := newServer(t)
	owner := ownerBrowser(t, s)
	viewer := userBrowser(t, s, owner, "MEMBER")

	var created struct {
		Channel gqlChannel `json:"channel"`
		Secret  *string    `json:"secret"`
	}
	createChannel(viewer, map[string]any{"kind": "DISCORD", "name": "Team", "url": "https://discord.com/api/webhooks/123/SECRETTOKEN"}).
		decode(t, "createNotificationChannel", &created)
	if c := created.Channel; c.Kind != "DISCORD" || c.Name != "Team" || c.Target != "discord.com/api/webhooks/…" || created.Secret != nil || c.CreatedAt == "" {
		t.Fatalf("created = %+v", created)
	}
	chID := created.Channel.ID

	var hook struct {
		Channel gqlChannel `json:"channel"`
		Secret  *string    `json:"secret"`
	}
	createChannel(viewer, map[string]any{"kind": "WEBHOOK", "url": "https://example.com/hook/PATHTOKEN"}).decode(t, "createNotificationChannel", &hook)
	if hook.Secret == nil || len(*hook.Secret) != 64 || hook.Channel.Name != "Webhook" {
		t.Fatalf("webhook = %+v", hook)
	}
	createChannel(viewer, map[string]any{"kind": "NTFY", "topic": "alerts", "token": "tk_secret"}).decode(t, "createNotificationChannel", &created)

	r := viewer.do(`{ notificationChannels { `+channelFields+` } }`, nil)
	for _, hidden := range []string{"SECRETTOKEN", "PATHTOKEN", "tk_secret", *hook.Secret} {
		if strings.Contains(r.raw, hidden) {
			t.Errorf("the list shows %q: %s", hidden, r.raw)
		}
	}
	if list := listChannels(t, viewer); len(list) != 3 || list[0].ID != chID || list[2].Target != "ntfy.sh/alerts" {
		t.Errorf("list = %+v", list)
	}
	if list := listChannels(t, owner); len(list) != 0 {
		t.Errorf("the owner sees the viewer's channels: %+v", list)
	}

	var renamed gqlChannel
	viewer.do(`mutation($id: ID!) { renameNotificationChannel(id: $id, name: "Ops") { `+channelFields+` } }`, map[string]any{"id": chID}).
		decode(t, "renameNotificationChannel", &renamed)
	if renamed.Name != "Ops" || renamed.ID != chID {
		t.Errorf("renamed = %+v", renamed)
	}

	// Test send to a receiver of the test, then a failing one.
	var hits int
	status := http.StatusNoContent
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(status)
	}))
	t.Cleanup(recv.Close)
	createChannel(viewer, map[string]any{"kind": "SLACK", "url": recv.URL + "/services/T/B/X"}).decode(t, "createNotificationChannel", &created)
	test := func(id string) (struct {
		OK    bool    `json:"ok"`
		Error *string `json:"error"`
	}, result) {
		var out struct {
			OK    bool    `json:"ok"`
			Error *string `json:"error"`
		}
		r := viewer.do(`mutation($id: ID!) { testNotificationChannel(id: $id) { ok error } }`, map[string]any{"id": id})
		if r.code() == "" {
			r.decode(t, "testNotificationChannel", &out)
		}
		return out, r
	}
	if res, _ := test(created.Channel.ID); !res.OK || res.Error != nil || hits != 1 {
		t.Errorf("test = %+v, hits %d", res, hits)
	}
	status = http.StatusInternalServerError
	if res, _ := test(created.Channel.ID); res.OK || res.Error == nil || !strings.HasPrefix(*res.Error, "HTTP 500") {
		t.Errorf("failing test = %+v", res)
	}
	for _, c := range listChannels(t, viewer) {
		if c.ID == created.Channel.ID && (c.LastSuccessAt == nil || c.LastErrorAt == nil || c.LastError == nil) {
			t.Errorf("status not kept: %+v", c)
		}
	}

	// Someone else's channel is not found, by every operation.
	for name, q := range map[string]string{
		"rename": `mutation($id: ID!) { renameNotificationChannel(id: $id, name: "x") { id } }`,
		"delete": `mutation($id: ID!) { deleteNotificationChannel(id: $id) }`,
		"test":   `mutation($id: ID!) { testNotificationChannel(id: $id) { ok } }`,
	} {
		if r := owner.do(q, map[string]any{"id": chID}); r.code() != "NOT_FOUND" || r.Errors[0].Message != "Channel not found" {
			t.Errorf("%s by the owner: %s", name, r.raw)
		}
	}
	if r := viewer.do(`mutation { deleteNotificationChannel(id: "nope") }`, nil); r.code() != "INVALID_INPUT" || r.field() != "id" {
		t.Errorf("bad id: %s", r.raw)
	}

	var ok bool
	viewer.do(`mutation($id: ID!) { deleteNotificationChannel(id: $id) }`, map[string]any{"id": chID}).decode(t, "deleteNotificationChannel", &ok)
	if !ok || len(listChannels(t, viewer)) != 3 {
		t.Errorf("delete = %v, %d channels left", ok, len(listChannels(t, viewer)))
	}
}

func TestNativeNotificationChannelsRejectBadInput(t *testing.T) {
	s := newServer(t)
	owner := ownerBrowser(t, s)
	cases := []struct {
		name         string
		in           map[string]any
		field, reson string
	}{
		{"telegram", map[string]any{"kind": "TELEGRAM"}, "kind", "not_allowed"},
		{"no url", map[string]any{"kind": "DISCORD"}, "url", "required"},
		{"ftp", map[string]any{"kind": "SLACK", "url": "ftp://example.com/x"}, "url", "invalid_format"},
		{"metadata address", map[string]any{"kind": "WEBHOOK", "url": "http://169.254.169.254/x"}, "url", "not_allowed"},
		{"topic", map[string]any{"kind": "NTFY", "topic": "a b"}, "topic", "invalid_format"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if r := createChannel(owner, c.in); r.code() != "INVALID_INPUT" || r.field() != c.field || r.reason() != c.reson {
				t.Errorf("%s", r.raw)
			}
		})
	}
	for i := 0; i < 10; i++ {
		if r := createChannel(owner, map[string]any{"kind": "DISCORD", "url": "https://discord.com/api/webhooks/" + strconv.Itoa(i) + "/t"}); r.code() != "" {
			t.Fatal(r.raw)
		}
	}
	if r := createChannel(owner, map[string]any{"kind": "DISCORD", "url": "https://discord.com/api/webhooks/11/t"}); r.code() != "INVALID_INPUT" || r.reason() != "too_many" {
		t.Errorf("11th channel: %s", r.raw)
	}
}

func TestNativeNotificationChannelsUnauthenticated(t *testing.T) {
	s := newServer(t)
	_ = ownerBrowser(t, s)
	anon := s.browser(t)
	id := uuid.NewString()
	for name, q := range map[string]string{
		"list":   `{ notificationChannels { id } }`,
		"create": `mutation { createNotificationChannel(input: {kind: DISCORD, url: "https://discord.com/x"}) { secret } }`,
		"rename": `mutation { renameNotificationChannel(id: "` + id + `", name: "x") { id } }`,
		"delete": `mutation { deleteNotificationChannel(id: "` + id + `") }`,
		"test":   `mutation { testNotificationChannel(id: "` + id + `") { ok } }`,
	} {
		if r := anon.do(q, nil); r.code() != "AUTHENTICATION_ERROR" {
			t.Errorf("%s: %s", name, r.raw)
		}
	}
}

func TestNativeNotificationChannelsNeedASession(t *testing.T) {
	s := newServer(t)
	owner := ownerBrowser(t, s)
	var created struct {
		Channel gqlChannel `json:"channel"`
	}
	createChannel(owner, map[string]any{"kind": "DISCORD", "url": "https://discord.com/api/webhooks/1/t"}).decode(t, "createNotificationChannel", &created)
	id := created.Channel.ID

	key := owner.do(`mutation { createApiKey(name: "bot") { key } }`, nil).str(t, "createApiKey", "key")
	api := s.apiClient(t, key)
	for name, q := range map[string]string{
		"create": `mutation { createNotificationChannel(input: {kind: DISCORD, url: "https://discord.com/api/webhooks/2/t"}) { secret } }`,
		"rename": `mutation { renameNotificationChannel(id: "` + id + `", name: "x") { id } }`,
		"delete": `mutation { deleteNotificationChannel(id: "` + id + `") }`,
		"test":   `mutation { testNotificationChannel(id: "` + id + `") { ok } }`,
	} {
		if r := api.do(q, nil); r.code() != "FORBIDDEN" || !strings.Contains(r.Errors[0].Message, "signed-in session") {
			t.Errorf("%s with an API key: %s", name, r.raw)
		}
	}
	// Nothing changed, and the key can still read the list.
	list := listChannels(t, api)
	if len(list) != 1 || list[0].ID != id || list[0].Name != "Discord" {
		t.Errorf("channels after the attempts = %+v", list)
	}
}

// serverWithBot is a server whose notification service knows a bot of that
// name; none when it is empty.
func serverWithBot(t *testing.T, bot string) server {
	t.Helper()
	s := newServer(t)
	deps := s.deps
	deps.Notifications = notification.New(s.pool, notification.Options{Now: time.Now, BaseURL: "http://yalkos.test", TelegramBot: bot})
	base, _ := url.Parse("http://yalkos.test")
	srv := httptest.NewServer(authn.Middleware(s.svc, base, quiet)(native.NewHandler(deps)))
	t.Cleanup(srv.Close)
	s.url = srv.URL
	return s
}

func TestNativeTelegramInfo(t *testing.T) {
	const query = `{ telegram { configured botUsername } }`
	type info struct {
		Configured  bool    `json:"configured"`
		BotUsername *string `json:"botUsername"`
	}
	var got info

	off := serverWithBot(t, "")
	ownerBrowser(t, off).do(query, nil).decode(t, "telegram", &got)
	if got.Configured || got.BotUsername != nil {
		t.Errorf("without a bot: %+v", got)
	}

	on := serverWithBot(t, "yalkos_bot")
	owner := ownerBrowser(t, on)
	owner.do(query, nil).decode(t, "telegram", &got)
	if !got.Configured || got.BotUsername == nil || *got.BotUsername != "yalkos_bot" {
		t.Errorf("with a bot: %+v", got)
	}
	// An API key may ask whether the bot is there.
	key := owner.do(`mutation { createApiKey(name: "bot") { key } }`, nil).str(t, "createApiKey", "key")
	on.apiClient(t, key).do(query, nil).decode(t, "telegram", &got)
	if !got.Configured {
		t.Errorf("with an API key: %+v", got)
	}
	if r := on.browser(t).do(query, nil); r.code() != "AUTHENTICATION_ERROR" {
		t.Errorf("anonymous: %s", r.raw)
	}
}

func TestNativeCreateTelegramLink(t *testing.T) {
	s := serverWithBot(t, "yalkos_bot")
	owner := ownerBrowser(t, s)
	viewer := userBrowser(t, s, owner, "MEMBER")

	var link string
	viewer.do(`mutation { createTelegramLink }`, nil).decode(t, "createTelegramLink", &link)
	code, ok := strings.CutPrefix(link, "https://t.me/yalkos_bot?start=")
	if !ok || len(code) < 20 {
		t.Fatalf("link = %q", link)
	}
	var n int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM telegram_link_codes WHERE user_id = $1 AND expires_at > now()`, viewerID(t, viewer)).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d codes stored, err %v", n, err)
	}

	// A leaked API key does not link a chat.
	key := viewer.do(`mutation { createApiKey(name: "bot") { key } }`, nil).str(t, "createApiKey", "key")
	if r := s.apiClient(t, key).do(`mutation { createTelegramLink }`, nil); r.code() != "FORBIDDEN" || !strings.Contains(r.Errors[0].Message, "signed-in session") {
		t.Errorf("with an API key: %s", r.raw)
	}
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM telegram_link_codes`).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d codes stored after the attempt, want 1", n)
	}
}

func TestNativeCreateTelegramLinkWithoutBot(t *testing.T) {
	s := serverWithBot(t, "")
	r := ownerBrowser(t, s).do(`mutation { createTelegramLink }`, nil)
	if r.code() != "TELEGRAM_NOT_CONFIGURED" || r.Errors[0].Message != "Telegram is not configured on this server." {
		t.Errorf("%s", r.raw)
	}
}
