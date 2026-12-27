package mail

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	htmltemplate "html/template"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	texttemplate "text/template"
	"time"
)

//go:embed templates locales
var files embed.FS

// Kind names an email template.
type Kind string

// Email kinds.
const (
	KindInvite        Kind = "invite"
	KindPasswordReset Kind = "password_reset"
	KindTest          Kind = "test"
	KindNotification  Kind = "notification"
	KindSecurity      Kind = "security"
)

// InviteData fills the invite email.
type InviteData struct {
	InviterName string
	Role        string
	URL         string
	BaseURL     string
	ExpiresAt   time.Time
}

// ResetData fills the password reset email.
type ResetData struct {
	URL          string
	BaseURL      string
	ValidMinutes int
}

// TestData fills the test email.
type TestData struct {
	SentBy  string
	BaseURL string
	SentAt  time.Time
}

// NotificationData fills the email of a digest of notifications. Subject and
// the lines are worded by the caller; More counts the issues left out.
type NotificationData struct {
	Subject               string
	Issues                []NotificationIssue
	More                  int
	InboxURL, SettingsURL string
	BaseURL               string
}

// NotificationIssue is one issue of a notification email: its events, one
// worded line each, oldest first.
type NotificationIssue struct {
	Identifier, Title, URL string
	Lines                  []string
}

// SecurityData fills the email about a change of a user's two-factor
// settings, or a sign-in with a recovery code.
type SecurityData struct {
	// Event is one of securityEvents.
	Event string
	At    time.Time
	// IP is the client address, shown for a sign-in.
	IP                   string
	SettingsURL, BaseURL string
}

const fallbackLang = "en"

// Catalogs and templates are parsed once; a broken embedded file stops the
// program at start, and the package tests catch it before that.
var (
	catalogs  = mustLoadCatalogs()
	templates = mustParseTemplates()
)

type kindTemplates struct {
	text *texttemplate.Template
	html *htmltemplate.Template
}

// Render fills the subject, text and HTML of the kind of email for the
// recipient to, in language lang (English when lang has no catalog). data
// must be the struct that belongs to the kind: InviteData, ResetData,
// TestData, NotificationData or SecurityData; links, the instance URL and
// times are required.
func Render(kind Kind, lang, to string, data any) (Message, error) {
	tmpl, ok := templates[kind]
	if !ok {
		return Message{}, fmt.Errorf("mail: unknown kind %q", kind)
	}
	vars, err := templateVars(kind, resolveLang(lang), data)
	if err != nil {
		return Message{}, err
	}

	var subject, text, html bytes.Buffer
	if err := tmpl.text.ExecuteTemplate(&subject, "subject", vars); err != nil {
		return Message{}, fmt.Errorf("mail: %s subject: %w", kind, err)
	}
	subj := strings.TrimSpace(subject.String())
	vars["subject"] = subj
	if err := tmpl.text.ExecuteTemplate(&text, "layout.txt.tmpl", vars); err != nil {
		return Message{}, fmt.Errorf("mail: %s text: %w", kind, err)
	}
	if err := tmpl.html.ExecuteTemplate(&html, "layout.html.tmpl", vars); err != nil {
		return Message{}, fmt.Errorf("mail: %s html: %w", kind, err)
	}
	return Message{
		To:      to,
		Subject: subj,
		Text:    strings.TrimSpace(text.String()) + "\n",
		HTML:    html.String(),
	}, nil
}

// Catalog keys chosen in Go rather than named in a template.
var roleKeys = map[string]string{
	"member": "role.member",
	"admin":  "role.admin",
}

const (
	keyValidOneHour = "password_reset.validOneHour"
	keyValidHours   = "password_reset.validHours"
	keyValidMinutes = "password_reset.validMinutes"
	keyMoreIssues   = "notification.moreIssues"
	keyUnknownIP    = "security.unknownAddress"
)

// securityEvents are the events a security email can be about; each has a
// "security.<event>.subject" and ".body" text.
var securityEvents = []string{
	"two_factor_on", "two_factor_off", "two_factor_reset",
	"authenticator_replaced", "recovery_codes_new", "recovery_sign_in",
}

// codeKeys lists every catalog key that Go code selects.
func codeKeys() []string {
	keys := []string{keyValidOneHour, keyValidHours, keyValidMinutes, keyUnknownIP}
	for _, e := range securityEvents {
		keys = append(keys, "security."+e+".subject", "security."+e+".body")
	}
	for _, k := range roleKeys {
		keys = append(keys, k)
	}
	return append(keys, notificationKeys...)
}

// field is one required value of the data for an email.
type field struct {
	name string
	set  bool
}

func requireFields(kind Kind, fields ...field) error {
	for _, f := range fields {
		if !f.set {
			return fmt.Errorf("mail: %s email needs %s", kind, f.name)
		}
	}
	return nil
}

// templateVars turns the kind's data into the values templates and catalog
// placeholders refer to by name. Texts that depend on a value (role name,
// link validity) are translated here, so templates print them as they are.
// Catalog placeholders take string values only.
func templateVars(kind Kind, lang string, data any) (map[string]any, error) {
	wrongData := fmt.Errorf("mail: %s email needs other data, got %T", kind, data)
	vars := map[string]any{"lang": lang}
	switch kind {
	case KindInvite:
		d, ok := data.(InviteData)
		if !ok {
			return nil, wrongData
		}
		if err := requireFields(kind,
			field{"URL", d.URL != ""},
			field{"BaseURL", d.BaseURL != ""},
			field{"ExpiresAt", !d.ExpiresAt.IsZero()},
		); err != nil {
			return nil, err
		}
		vars["inviter"] = d.InviterName
		vars["url"] = d.URL
		vars["expires"] = formatTime(d.ExpiresAt)
		vars["baseURL"] = d.BaseURL
		// An unknown role is shown as it is.
		vars["role"] = d.Role
		if key, ok := roleKeys[d.Role]; ok {
			role, err := translate(key, vars)
			if err != nil {
				return nil, err
			}
			vars["role"] = role
		}
	case KindPasswordReset:
		d, ok := data.(ResetData)
		if !ok {
			return nil, wrongData
		}
		if err := requireFields(kind,
			field{"URL", d.URL != ""},
			field{"BaseURL", d.BaseURL != ""},
			field{"a positive ValidMinutes", d.ValidMinutes > 0},
		); err != nil {
			return nil, err
		}
		vars["url"] = d.URL
		vars["baseURL"] = d.BaseURL
		vars["hours"] = strconv.Itoa(d.ValidMinutes / 60)
		vars["minutes"] = strconv.Itoa(d.ValidMinutes)
		key := keyValidMinutes
		switch {
		case d.ValidMinutes == 60:
			key = keyValidOneHour
		case d.ValidMinutes%60 == 0:
			key = keyValidHours
		}
		validity, err := translate(key, vars)
		if err != nil {
			return nil, err
		}
		vars["validity"] = validity
	case KindTest:
		d, ok := data.(TestData)
		if !ok {
			return nil, wrongData
		}
		if err := requireFields(kind,
			field{"BaseURL", d.BaseURL != ""},
			field{"SentAt", !d.SentAt.IsZero()},
		); err != nil {
			return nil, err
		}
		vars["sentBy"] = d.SentBy
		vars["sentAt"] = formatTime(d.SentAt)
		vars["baseURL"] = d.BaseURL
	case KindNotification:
		d, ok := data.(NotificationData)
		if !ok {
			return nil, wrongData
		}
		if err := requireFields(kind,
			field{"Subject", d.Subject != ""},
			field{"Issues", len(d.Issues) > 0},
			field{"InboxURL", d.InboxURL != ""},
			field{"SettingsURL", d.SettingsURL != ""},
			field{"BaseURL", d.BaseURL != ""},
		); err != nil {
			return nil, err
		}
		vars["subject"] = d.Subject
		vars["issues"] = d.Issues
		vars["inboxURL"] = d.InboxURL
		vars["settingsURL"] = d.SettingsURL
		vars["baseURL"] = d.BaseURL
		// Empty when every issue is listed; the templates leave it out then.
		vars["more"] = ""
		if d.More > 0 {
			more, err := translate(keyMoreIssues, map[string]any{"lang": lang, "count": strconv.Itoa(d.More)})
			if err != nil {
				return nil, err
			}
			vars["more"] = more
		}
	case KindSecurity:
		d, ok := data.(SecurityData)
		if !ok {
			return nil, wrongData
		}
		if err := requireFields(kind,
			field{"a known Event", slices.Contains(securityEvents, d.Event)},
			field{"At", !d.At.IsZero()},
			field{"SettingsURL", d.SettingsURL != ""},
			field{"BaseURL", d.BaseURL != ""},
		); err != nil {
			return nil, err
		}
		vars["settingsURL"] = d.SettingsURL
		vars["baseURL"] = d.BaseURL
		vars["at"] = formatTime(d.At)
		vars["ip"] = d.IP
		if d.IP == "" {
			unknown, err := translate(keyUnknownIP, vars)
			if err != nil {
				return nil, err
			}
			vars["ip"] = unknown
		}
		for _, part := range []string{"subject", "body"} {
			text, err := translate("security."+d.Event+"."+part, vars)
			if err != nil {
				return nil, err
			}
			vars[part] = text
		}
	default:
		return nil, fmt.Errorf("mail: unknown kind %q", kind)
	}
	return vars, nil
}

// formatTime writes t in UTC as YYYY-MM-DD HH:mm UTC.
func formatTime(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04") + " UTC"
}

// resolveLang picks the catalog for lang: the exact tag, then its primary
// subtag ("pt-BR" → "pt"), then English.
func resolveLang(lang string) string {
	lang = strings.ToLower(strings.ReplaceAll(lang, "_", "-"))
	if _, ok := catalogs[lang]; ok {
		return lang
	}
	if base, _, ok := strings.Cut(lang, "-"); ok {
		if _, ok := catalogs[base]; ok {
			return base
		}
	}
	return fallbackLang
}

// translate looks key up in the catalog of vars["lang"], falling back to
// English, and fills its {name} placeholders from the string values of vars.
// Templates call it as {{t "key" .}}.
func translate(key string, vars map[string]any) (string, error) {
	lang, _ := vars["lang"].(string)
	msg, ok := catalogs[lang][key]
	if !ok {
		msg, ok = catalogs[fallbackLang][key]
	}
	if !ok {
		return "", fmt.Errorf("mail: no text for %q", key)
	}
	var b strings.Builder
	for {
		start := strings.IndexByte(msg, '{')
		if start < 0 {
			break
		}
		end := strings.IndexByte(msg[start:], '}')
		if end < 0 {
			break
		}
		name := msg[start+1 : start+end]
		value, ok := vars[name].(string)
		if !ok {
			return "", fmt.Errorf("mail: text %q needs {%s}", key, name)
		}
		b.WriteString(msg[:start])
		b.WriteString(value)
		msg = msg[start+end+1:]
	}
	b.WriteString(msg)
	return b.String(), nil
}

// Translate looks key up in the catalog of lang (English when lang has none)
// and fills its {name} placeholders from vars. It words the texts of
// notifications, which go to channels as well as email.
func Translate(lang, key string, vars map[string]string) (string, error) {
	filled := make(map[string]any, len(vars)+1)
	for k, v := range vars {
		filled[k] = v
	}
	filled["lang"] = resolveLang(lang)
	return translate(key, filled)
}

func mustLoadCatalogs() map[string]map[string]string {
	paths, err := fs.Glob(files, "locales/*.json")
	if err != nil {
		panic(err)
	}
	out := make(map[string]map[string]string, len(paths))
	for _, p := range paths {
		raw, err := files.ReadFile(p)
		if err != nil {
			panic(err)
		}
		var catalog map[string]string
		if err := json.Unmarshal(raw, &catalog); err != nil {
			panic(fmt.Sprintf("mail: %s: %v", p, err))
		}
		out[strings.TrimSuffix(path.Base(p), ".json")] = catalog
	}
	if _, ok := out[fallbackLang]; !ok {
		panic("mail: no " + fallbackLang + " catalog")
	}
	return out
}

func mustParseTemplates() map[Kind]kindTemplates {
	funcs := map[string]any{"t": translate}
	out := map[Kind]kindTemplates{}
	for _, kind := range []Kind{KindInvite, KindPasswordReset, KindTest, KindNotification, KindSecurity} {
		text := texttemplate.Must(texttemplate.New(string(kind)).
			Option("missingkey=error").Funcs(funcs).
			ParseFS(files, "templates/layout.txt.tmpl", "templates/"+string(kind)+".txt.tmpl"))
		html := htmltemplate.Must(htmltemplate.New(string(kind)).
			Option("missingkey=error").Funcs(funcs).
			ParseFS(files, "templates/layout.html.tmpl", "templates/"+string(kind)+".html.tmpl"))
		out[kind] = kindTemplates{text: text, html: html}
	}
	return out
}
