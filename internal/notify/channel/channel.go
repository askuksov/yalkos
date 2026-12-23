// Package channel sends a digest to a person's own channel: Discord, ntfy, a
// Slack-compatible incoming webhook, a signed generic webhook or a Telegram
// chat. Channels hold secrets (webhook tokens, access tokens, signing
// secrets): nothing here puts them into an error or a log line.
package channel

import (
	"context"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/netguard"
)

// Kind is the kind of a channel.
type Kind string

// Kinds.
const (
	KindTelegram Kind = "telegram"
	KindDiscord  Kind = "discord"
	KindNtfy     Kind = "ntfy"
	KindSlack    Kind = "slack"
	KindWebhook  Kind = "webhook"
)

// Kinds lists every kind.
var Kinds = []Kind{KindTelegram, KindDiscord, KindNtfy, KindSlack, KindWebhook}

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool {
	for _, v := range Kinds {
		if k == v {
			return true
		}
	}
	return false
}

// DefaultNtfyServer is the ntfy server used when a channel names none.
const DefaultNtfyServer = "https://ntfy.sh"

// Limits of the stored settings.
const (
	maxURL   = 2048
	maxToken = 512
)

// Config is the settings of a channel; which fields count depends on the
// kind. It is stored as JSON.
type Config struct {
	// URL is the webhook of Discord, Slack-compatible and generic channels.
	URL string `json:"url,omitempty"`
	// Server, Topic and Token are those of ntfy; Token is optional.
	Server string `json:"server,omitempty"`
	Topic  string `json:"topic,omitempty"`
	Token  string `json:"token,omitempty"`
	// Secret signs the bodies of a generic webhook.
	Secret string `json:"secret,omitempty"`
	// ChatID and Username are those of a Telegram chat.
	Username string `json:"username,omitempty"`
	ChatID   int64  `json:"chat_id,omitempty"`
}

var topicPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

const (
	msgBadURL    = "use an absolute https URL"
	msgBadURLAny = "use an absolute http or https URL"
	msgNoAddress = "this address is not allowed"
	msgNoQuery   = "use an address without a query"
	msgBadChar   = "contains an invalid character"
	msgTooLong   = "is too long"
)

// Validate checks the settings of a channel about to be saved. Addresses must
// be https, or http as well when allowPrivate (private targets are allowed:
// a test or home setup). A host name is checked when it is dialed. Telegram
// channels are made by the bot, not by hand.
func Validate(k Kind, c Config, allowPrivate bool) error {
	switch k {
	case KindDiscord, KindSlack, KindWebhook:
		_, err := validURL("url", c.URL, allowPrivate)
		return err
	case KindNtfy:
		u, err := validURL("server", ntfyServer(c), allowPrivate)
		if err != nil {
			return err
		}
		// The topic is added to the server address as a path.
		if u.RawQuery != "" || u.ForceQuery {
			return kit.Input("server", kit.ReasonInvalidFormat, msgNoQuery)
		}
		if !topicPattern.MatchString(c.Topic) {
			return kit.Input("topic", kit.ReasonInvalidFormat, "use 1 to 64 letters, digits, - or _")
		}
		if c.Token != "" {
			if utf8.RuneCountInString(c.Token) > maxToken {
				return kit.Input("token", kit.ReasonTooLong, msgTooLong).With("max", maxToken)
			}
			if strings.IndexFunc(c.Token, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
				return kit.Input("token", kit.ReasonInvalidFormat, msgBadChar)
			}
		}
		return nil
	case KindTelegram:
		return kit.Input("kind", kit.ReasonNotAllowed, "connect Telegram through the bot")
	}
	return kit.Input("kind", kit.ReasonInvalidFormat, "unknown kind")
}

// ntfyServer is the server of an ntfy channel: the default when none is set.
func ntfyServer(c Config) string {
	if s := strings.TrimSpace(c.Server); s != "" {
		return s
	}
	return DefaultNtfyServer
}

// validURL checks an address: absolute, https (http too when allowPrivate), a
// host, no user info, no fragment. A host that is an IP literal in a
// forbidden range is refused here; host names are checked when dialing.
func validURL(field, raw string, allowPrivate bool) (*url.URL, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, kit.Input(field, kit.ReasonRequired, "is required")
	}
	msg := msgBadURL
	if allowPrivate {
		msg = msgBadURLAny
	}
	bad := kit.Input(field, kit.ReasonInvalidFormat, msg)
	if utf8.RuneCountInString(raw) > maxURL {
		return nil, kit.Input(field, kit.ReasonTooLong, msgTooLong).With("max", maxURL)
	}
	if raw != strings.TrimSpace(raw) || strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
		return nil, bad
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.Contains(raw, "#") {
		return nil, bad
	}
	if u.Scheme != "https" && (!allowPrivate || u.Scheme != "http") {
		return nil, bad
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && netguard.Check(ip, allowPrivate) != nil {
		return nil, kit.Input(field, kit.ReasonNotAllowed, msgNoAddress)
	}
	return u, nil
}

// Mask is what may be shown of a channel's target: the host and what is not a
// secret, never a token or a path that holds one.
func Mask(k Kind, c Config) string {
	switch k {
	case KindTelegram:
		if c.Username == "" {
			return "Telegram"
		}
		return "@" + strings.TrimPrefix(c.Username, "@")
	case KindNtfy:
		host := hostOf(ntfyServer(c))
		if host == "" {
			host = "ntfy"
		}
		return host + "/" + c.Topic
	case KindDiscord:
		host := hostOf(c.URL)
		if u, err := url.Parse(c.URL); err == nil && strings.HasPrefix(u.Path, "/api/webhooks") {
			return host + "/api/webhooks/…"
		}
		return maskedHost(c.URL)
	case KindSlack, KindWebhook:
		return maskedHost(c.URL)
	}
	return string(k)
}

// hostOf is the host (and port) of an address, empty when it has none.
func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}

// maskedHost is the host of an address, with "/…" when it has a path.
func maskedHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "…"
	}
	if u.Path == "" || u.Path == "/" {
		return u.Host
	}
	return u.Host + "/…"
}

// Telegram sends messages of a bot to chats.
type Telegram interface {
	// SendMessage sends html (Telegram's HTML subset) to a chat. An error
	// should be a *Error; any other is shown without its text, which might
	// hold the bot token.
	SendMessage(ctx context.Context, chatID int64, html string) error
}

// Error is a failed send. Text never holds the address, a token or a secret.
// Permanent means that sending again will not help: the receiver refused the
// request itself (4xx except 408 and 429).
type Error struct {
	Status    int
	Text      string
	Permanent bool
}

func (e *Error) Error() string { return e.Text }
