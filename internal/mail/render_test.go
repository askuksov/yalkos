package mail_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"text/template"
	"text/template/parse"
	"time"

	ymail "github.com/askuksov/yalkos/internal/mail"
)

var (
	inviteData = ymail.InviteData{
		InviterName: "Olga <b>",
		Role:        "member",
		URL:         "https://t.example/invite/T",
		BaseURL:     "https://t.example",
		ExpiresAt:   time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC),
	}
	resetData = ymail.ResetData{
		URL:          "https://t.example/reset-password/R",
		BaseURL:      "https://t.example",
		ValidMinutes: 60,
	}
	testData = ymail.TestData{
		SentBy:  "Olga",
		BaseURL: "https://t.example",
		SentAt:  time.Date(2026, 12, 8, 9, 30, 0, 0, time.UTC),
	}
	notificationData = ymail.NotificationData{
		Subject: "3 updates in 32 issues",
		Issues: []ymail.NotificationIssue{
			{Identifier: "YLK-14", Title: "Notify <b>people</b>", URL: "https://t.example/issue/YLK-14",
				Lines: []string{"Anna assigned you", "Bob via MCP changed state Todo → In Progress"}},
			{Identifier: "YLK-20", Title: "Fix login", URL: "https://t.example/issue/YLK-20",
				Lines: []string{`Bob commented: "looks <i>good</i>"`}},
		},
		More:        30,
		InboxURL:    "https://t.example/inbox",
		SettingsURL: "https://t.example/settings/notifications",
		BaseURL:     "https://t.example",
	}
	securityData = ymail.SecurityData{
		Event:       "recovery_sign_in",
		At:          time.Date(2026, 12, 8, 11, 30, 0, 0, time.FixedZone("", 2*3600)),
		IP:          "203.0.113.7",
		SettingsURL: "https://t.example/settings/security",
		BaseURL:     "https://t.example",
	}
)

func render(t *testing.T, kind ymail.Kind, lang string, data any) ymail.Message {
	t.Helper()
	m, err := ymail.Render(kind, lang, "x@y.z", data)
	if err != nil {
		t.Fatalf("Render(%s): %v", kind, err)
	}
	if m.To != "x@y.z" {
		t.Errorf("To = %q", m.To)
	}
	for _, s := range []string{"<script", "<img", "http://", "<link", "@import", "url("} {
		if strings.Contains(strings.ToLower(m.HTML), s) {
			t.Errorf("HTML contains %q", s)
		}
	}
	if !strings.Contains(m.Text, "https://t.example\n") || !strings.Contains(m.HTML, `href="https://t.example"`) {
		t.Error("footer does not show the instance URL")
	}
	return m
}

func TestRenderInvite(t *testing.T) {
	m := render(t, ymail.KindInvite, "en", inviteData)
	if m.Subject != "You're invited to Yalkos" {
		t.Errorf("Subject = %q", m.Subject)
	}
	for _, s := range []string{inviteData.URL, "Olga <b>", "as a member.", "2026-12-15 10:00 UTC"} {
		if !strings.Contains(m.Text, s) {
			t.Errorf("Text lacks %q:\n%s", s, m.Text)
		}
	}
	for _, s := range []string{"Olga &lt;b&gt;", `href="https://t.example/invite/T"`, "2026-12-15 10:00 UTC"} {
		if !strings.Contains(m.HTML, s) {
			t.Errorf("HTML lacks %q:\n%s", s, m.HTML)
		}
	}
	if strings.Contains(m.HTML, "Olga <b>") {
		t.Error("inviter name not escaped in HTML")
	}
}

func TestRenderInviteRole(t *testing.T) {
	for role, want := range map[string]string{
		"member": "as a member.",
		"admin":  "as an admin.",
		"guest":  "as guest.", // unknown roles fall back to the raw value
	} {
		d := inviteData
		d.Role = role
		m := render(t, ymail.KindInvite, "en", d)
		if !strings.Contains(m.Text, want) || !strings.Contains(m.HTML, want) {
			t.Errorf("role %q: want %q in text and HTML:\n%s\n%s", role, want, m.Text, m.HTML)
		}
	}
}

func TestRenderPasswordReset(t *testing.T) {
	m := render(t, ymail.KindPasswordReset, "en", resetData)
	if m.Subject != "Reset your Yalkos password" {
		t.Errorf("Subject = %q", m.Subject)
	}
	for _, s := range []string{resetData.URL, "1 hour", "your password is unchanged"} {
		if !strings.Contains(m.Text, s) {
			t.Errorf("Text lacks %q:\n%s", s, m.Text)
		}
	}
	if !strings.Contains(m.HTML, `href="https://t.example/reset-password/R"`) {
		t.Errorf("HTML lacks the link:\n%s", m.HTML)
	}
}

func TestRenderPasswordResetValidity(t *testing.T) {
	for minutes, want := range map[int]string{60: "1 hour.", 120: "2 hours.", 30: "30 minutes.", 90: "90 minutes."} {
		d := resetData
		d.ValidMinutes = minutes
		m := render(t, ymail.KindPasswordReset, "en", d)
		if !strings.Contains(m.Text, want) {
			t.Errorf("ValidMinutes %d: Text lacks %q:\n%s", minutes, want, m.Text)
		}
	}
}

func TestRenderTest(t *testing.T) {
	m := render(t, ymail.KindTest, "en", testData)
	if m.Subject != "Yalkos test email" {
		t.Errorf("Subject = %q", m.Subject)
	}
	for _, s := range []string{"2026-12-08 09:30 UTC", "Olga"} {
		if !strings.Contains(m.Text, s) {
			t.Errorf("Text lacks %q:\n%s", s, m.Text)
		}
	}
}

func TestRenderNotification(t *testing.T) {
	m := render(t, ymail.KindNotification, "en", notificationData)
	if m.Subject != "3 updates in 32 issues" {
		t.Errorf("Subject = %q", m.Subject)
	}
	for _, s := range []string{
		"YLK-14 Notify <b>people</b>\n• Anna assigned you\n• Bob via MCP changed state Todo → In Progress\nhttps://t.example/issue/YLK-14\n",
		"YLK-20 Fix login\n• Bob commented: \"looks <i>good</i>\"\nhttps://t.example/issue/YLK-20\n",
		"…and 30 more in your inbox",
		"https://t.example/inbox",
		"Manage notifications: https://t.example/settings/notifications\n",
	} {
		if !strings.Contains(m.Text, s) {
			t.Errorf("Text lacks %q:\n%s", s, m.Text)
		}
	}
	for _, s := range []string{
		`href="https://t.example/issue/YLK-14"`, "Notify &lt;b&gt;people&lt;/b&gt;", "looks &lt;i&gt;good&lt;/i&gt;",
		"…and 30 more in your inbox", `href="https://t.example/inbox"`,
		`Manage notifications: <a href="https://t.example/settings/notifications"`,
	} {
		if !strings.Contains(m.HTML, s) {
			t.Errorf("HTML lacks %q:\n%s", s, m.HTML)
		}
	}
	if strings.Contains(m.HTML, "<b>people") || strings.Contains(m.HTML, "<i>good") {
		t.Error("titles or lines not escaped in HTML")
	}

	// Everything listed: no count of the rest.
	d := notificationData
	d.More = 0
	m = render(t, ymail.KindNotification, "en", d)
	if strings.Contains(m.Text, "more in your inbox") || strings.Contains(m.HTML, "more in your inbox") {
		t.Errorf("More = 0 still counts the rest:\n%s", m.Text)
	}
}

func TestRenderSecurity(t *testing.T) {
	const warning = "If this was not you, change your password and contact the workspace owner."
	subjects := map[string]string{}
	for _, event := range []string{"two_factor_on", "two_factor_off", "two_factor_reset",
		"authenticator_replaced", "recovery_codes_new", "recovery_sign_in"} {
		d := securityData
		d.Event = event
		m := render(t, ymail.KindSecurity, "en", d)
		if other, ok := subjects[m.Subject]; ok || m.Subject == "" {
			t.Errorf("%s: subject %q is empty or that of %s", event, m.Subject, other)
		}
		subjects[m.Subject] = event
		if !strings.Contains(m.Text, warning+"\n\nSent by Yalkos\n") || !strings.Contains(m.HTML, warning) {
			t.Errorf("%s: does not end with the warning:\n%s", event, m.Text)
		}
		for _, s := range []string{m.Text, m.HTML} {
			if !strings.Contains(s, d.SettingsURL) {
				t.Errorf("%s: no settings link:\n%s", event, s)
			}
			signIn := strings.Contains(s, "2026-12-08 09:30 UTC") && strings.Contains(s, d.IP)
			if signIn != (event == "recovery_sign_in") {
				t.Errorf("%s: time and address shown = %v:\n%s", event, signIn, s)
			}
		}
	}

	d := securityData
	d.IP = ""
	if m := render(t, ymail.KindSecurity, "en", d); !strings.Contains(m.Text, "from an unknown address.") {
		t.Errorf("sign-in without an address:\n%s", m.Text)
	}
}

func TestRenderGolden(t *testing.T) {
	for _, c := range []struct {
		kind ymail.Kind
		data any
	}{
		{ymail.KindInvite, inviteData},
		{ymail.KindPasswordReset, resetData},
		{ymail.KindTest, testData},
		{ymail.KindNotification, notificationData},
		{ymail.KindSecurity, securityData},
	} {
		m := render(t, c.kind, "en", c.data)
		checkGolden(t, string(c.kind)+".txt.golden", "Subject: "+m.Subject+"\n\n"+m.Text)
		checkGolden(t, string(c.kind)+".html.golden", m.HTML)
	}
}

func TestRenderUnknownLangFallsBack(t *testing.T) {
	want := render(t, ymail.KindInvite, "en", inviteData)
	got := render(t, ymail.KindInvite, "de", inviteData)
	if got != want {
		t.Errorf("de render differs from en:\n%+v\n%+v", got, want)
	}
}

func TestRenderRejectsBadData(t *testing.T) {
	invite := func(f func(*ymail.InviteData)) ymail.InviteData { d := inviteData; f(&d); return d }
	reset := func(f func(*ymail.ResetData)) ymail.ResetData { d := resetData; f(&d); return d }
	test := func(f func(*ymail.TestData)) ymail.TestData { d := testData; f(&d); return d }
	note := func(f func(*ymail.NotificationData)) ymail.NotificationData { d := notificationData; f(&d); return d }
	sec := func(f func(*ymail.SecurityData)) ymail.SecurityData { d := securityData; f(&d); return d }
	cases := []struct {
		name string
		kind ymail.Kind
		data any
	}{
		{"unknown kind", ymail.Kind("nope"), inviteData},
		{"invite with reset data", ymail.KindInvite, resetData},
		{"invite pointer", ymail.KindInvite, &inviteData},
		{"invite without URL", ymail.KindInvite, invite(func(d *ymail.InviteData) { d.URL = "" })},
		{"invite without BaseURL", ymail.KindInvite, invite(func(d *ymail.InviteData) { d.BaseURL = "" })},
		{"invite without ExpiresAt", ymail.KindInvite, invite(func(d *ymail.InviteData) { d.ExpiresAt = time.Time{} })},
		{"reset without URL", ymail.KindPasswordReset, reset(func(d *ymail.ResetData) { d.URL = "" })},
		{"reset without BaseURL", ymail.KindPasswordReset, reset(func(d *ymail.ResetData) { d.BaseURL = "" })},
		{"reset without validity", ymail.KindPasswordReset, reset(func(d *ymail.ResetData) { d.ValidMinutes = 0 })},
		{"reset with negative validity", ymail.KindPasswordReset, reset(func(d *ymail.ResetData) { d.ValidMinutes = -60 })},
		{"test without BaseURL", ymail.KindTest, test(func(d *ymail.TestData) { d.BaseURL = "" })},
		{"test without SentAt", ymail.KindTest, test(func(d *ymail.TestData) { d.SentAt = time.Time{} })},
		{"notification with test data", ymail.KindNotification, testData},
		{"notification without Subject", ymail.KindNotification, note(func(d *ymail.NotificationData) { d.Subject = "" })},
		{"notification without issues", ymail.KindNotification, note(func(d *ymail.NotificationData) { d.Issues = nil })},
		{"notification without InboxURL", ymail.KindNotification, note(func(d *ymail.NotificationData) { d.InboxURL = "" })},
		{"notification without SettingsURL", ymail.KindNotification, note(func(d *ymail.NotificationData) { d.SettingsURL = "" })},
		{"notification without BaseURL", ymail.KindNotification, note(func(d *ymail.NotificationData) { d.BaseURL = "" })},
		{"security with test data", ymail.KindSecurity, testData},
		{"security with unknown event", ymail.KindSecurity, sec(func(d *ymail.SecurityData) { d.Event = "notYou" })},
		{"security without At", ymail.KindSecurity, sec(func(d *ymail.SecurityData) { d.At = time.Time{} })},
		{"security without SettingsURL", ymail.KindSecurity, sec(func(d *ymail.SecurityData) { d.SettingsURL = "" })},
		{"security without BaseURL", ymail.KindSecurity, sec(func(d *ymail.SecurityData) { d.BaseURL = "" })},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := ymail.Render(c.kind, "en", "x@y.z", c.data); err == nil {
				t.Error("accepted")
			}
		})
	}
}

func TestCatalogKeysUsed(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("locales", "en.json"))
	if err != nil {
		t.Fatal(err)
	}
	var catalog map[string]string
	if err := json.Unmarshal(raw, &catalog); err != nil {
		t.Fatalf("en.json: %v", err)
	}

	files, err := filepath.Glob(filepath.Join("templates", "*.tmpl"))
	if err != nil || len(files) == 0 {
		t.Fatalf("templates: %v (%d files)", err, len(files))
	}
	used := map[string]bool{}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		set, err := template.New(f).Funcs(template.FuncMap{"t": func() string { return "" }}).Parse(string(src))
		if err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		for _, tmpl := range set.Templates() {
			if tmpl.Tree != nil {
				collectKeys(tmpl.Root, used)
			}
		}
	}

	// Some keys are chosen in Go (role names, link validity) instead of
	// being named in a template.
	for _, key := range ymail.CodeKeys() {
		used[key] = true
	}

	for key := range used {
		if _, ok := catalog[key]; !ok {
			t.Errorf("%q is used but missing in en.json", key)
		}
	}
	keys := make([]string, 0, len(catalog))
	for key := range catalog {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		if !used[key] {
			t.Errorf("en.json key %q is used by no template and no Go code", key)
		}
	}
}

// collectKeys records the string argument of every `t "key" ...` call.
func collectKeys(node parse.Node, used map[string]bool) {
	switch n := node.(type) {
	case *parse.ListNode:
		if n == nil {
			return
		}
		for _, c := range n.Nodes {
			collectKeys(c, used)
		}
	case *parse.ActionNode:
		collectKeys(n.Pipe, used)
	case *parse.PipeNode:
		if n == nil {
			return
		}
		for _, cmd := range n.Cmds {
			if len(cmd.Args) >= 2 {
				if id, ok := cmd.Args[0].(*parse.IdentifierNode); ok && id.Ident == "t" {
					if s, ok := cmd.Args[1].(*parse.StringNode); ok {
						used[s.Text] = true
					}
				}
			}
			for _, a := range cmd.Args {
				collectKeys(a, used)
			}
		}
	case *parse.IfNode:
		collectKeys(n.Pipe, used)
		collectKeys(n.List, used)
		collectKeys(n.ElseList, used)
	case *parse.RangeNode:
		collectKeys(n.Pipe, used)
		collectKeys(n.List, used)
		collectKeys(n.ElseList, used)
	case *parse.WithNode:
		collectKeys(n.Pipe, used)
		collectKeys(n.List, used)
		collectKeys(n.ElseList, used)
	case *parse.TemplateNode:
		collectKeys(n.Pipe, used)
	}
}
