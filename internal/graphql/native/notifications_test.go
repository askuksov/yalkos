package native_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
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
