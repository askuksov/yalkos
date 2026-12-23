package channel_test

import (
	"errors"
	"testing"

	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/notify/channel"
)

func TestValidate(t *testing.T) {
	cases := []struct {
		name         string
		k            channel.Kind
		c            channel.Config
		allowPrivate bool
		field        string // empty: valid
		reason       kit.Reason
	}{
		{"discord https", channel.KindDiscord, channel.Config{URL: "https://discord.com/api/webhooks/1/tok"}, false, "", ""},
		{"discord http refused", channel.KindDiscord, channel.Config{URL: "http://discord.com/api/webhooks/1/tok"}, false, "url", kit.ReasonInvalidFormat},
		{"discord http allowed when private is", channel.KindDiscord, channel.Config{URL: "http://chat.lan/hook"}, true, "", ""},
		{"empty url", channel.KindSlack, channel.Config{}, false, "url", kit.ReasonRequired},
		{"blank url", channel.KindWebhook, channel.Config{URL: "  "}, false, "url", kit.ReasonRequired},
		{"user info", channel.KindSlack, channel.Config{URL: "https://u:p@hooks.slack.com/x"}, false, "url", kit.ReasonInvalidFormat},
		{"fragment", channel.KindSlack, channel.Config{URL: "https://hooks.slack.com/x#y"}, false, "url", kit.ReasonInvalidFormat},
		{"other scheme", channel.KindSlack, channel.Config{URL: "ftp://hooks.slack.com/x"}, true, "url", kit.ReasonInvalidFormat},
		{"no host", channel.KindSlack, channel.Config{URL: "https:///x"}, false, "url", kit.ReasonInvalidFormat},
		{"loopback literal", channel.KindWebhook, channel.Config{URL: "https://127.0.0.1/x"}, false, "url", kit.ReasonNotAllowed},
		{"loopback literal allowed", channel.KindWebhook, channel.Config{URL: "http://127.0.0.1/x"}, true, "", ""},
		{"metadata literal always refused", channel.KindWebhook, channel.Config{URL: "http://169.254.169.254/x"}, true, "url", kit.ReasonNotAllowed},
		{"url too long", channel.KindWebhook, channel.Config{URL: "https://example.com/" + string(make([]byte, 2100))}, false, "url", kit.ReasonTooLong},
		{"ntfy default server", channel.KindNtfy, channel.Config{Topic: "alerts"}, false, "", ""},
		{"ntfy own server and token", channel.KindNtfy, channel.Config{Server: "https://ntfy.example.com", Topic: "a_b-9", Token: "tk_x"}, false, "", ""},
		{"ntfy http server refused", channel.KindNtfy, channel.Config{Server: "http://ntfy.example.com", Topic: "a"}, false, "server", kit.ReasonInvalidFormat},
		{"ntfy server with a path", channel.KindNtfy, channel.Config{Server: "https://ntfy.example.com/sub", Topic: "a"}, false, "", ""},
		{"ntfy server with a query refused", channel.KindNtfy, channel.Config{Server: "https://ntfy.example.com?key=x", Topic: "a"}, false, "server", kit.ReasonInvalidFormat},
		{"ntfy server with an empty query refused", channel.KindNtfy, channel.Config{Server: "https://ntfy.example.com/?", Topic: "a"}, false, "server", kit.ReasonInvalidFormat},
		{"ntfy no topic", channel.KindNtfy, channel.Config{}, false, "topic", kit.ReasonInvalidFormat},
		{"ntfy topic with slash", channel.KindNtfy, channel.Config{Topic: "a/b"}, false, "topic", kit.ReasonInvalidFormat},
		{"ntfy topic too long", channel.KindNtfy, channel.Config{Topic: string(make([]byte, 65))}, false, "topic", kit.ReasonInvalidFormat},
		{"ntfy token with a line break", channel.KindNtfy, channel.Config{Topic: "a", Token: "x\r\nHost: y"}, false, "token", kit.ReasonInvalidFormat},
		{"telegram is not made by hand", channel.KindTelegram, channel.Config{ChatID: 1}, false, "kind", kit.ReasonNotAllowed},
		{"unknown kind", channel.Kind("sms"), channel.Config{}, false, "kind", kit.ReasonInvalidFormat},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := channel.Validate(c.k, c.c, c.allowPrivate)
			if c.field == "" {
				if err != nil {
					t.Fatalf("Validate = %v, want nil", err)
				}
				return
			}
			var in *kit.InputError
			if !errors.As(err, &in) || in.Field != c.field || in.Reason != c.reason {
				t.Fatalf("Validate = %#v, want input error %s/%s", err, c.field, c.reason)
			}
		})
	}
}

func TestMask(t *testing.T) {
	cases := []struct {
		name string
		k    channel.Kind
		c    channel.Config
		want string
	}{
		{"discord", channel.KindDiscord, channel.Config{URL: "https://discord.com/api/webhooks/123/SECRETTOKEN"}, "discord.com/api/webhooks/…"},
		{"slack", channel.KindSlack, channel.Config{URL: "https://hooks.slack.com/services/T0/B0/SECRET"}, "hooks.slack.com/…"},
		{"webhook with port", channel.KindWebhook, channel.Config{URL: "https://example.com:8443/in?key=SECRET", Secret: "S"}, "example.com:8443/…"},
		{"webhook without path", channel.KindWebhook, channel.Config{URL: "https://example.com/"}, "example.com"},
		{"ntfy default", channel.KindNtfy, channel.Config{Topic: "alerts", Token: "tk_secret"}, "ntfy.sh/alerts"},
		{"ntfy server", channel.KindNtfy, channel.Config{Server: "https://ntfy.example.com", Topic: "a"}, "ntfy.example.com/a"},
		{"telegram", channel.KindTelegram, channel.Config{Username: "anna", ChatID: 7}, "@anna"},
		{"broken url", channel.KindSlack, channel.Config{URL: "::"}, "…"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := channel.Mask(c.k, c.c); got != c.want {
				t.Errorf("Mask = %q, want %q", got, c.want)
			}
		})
	}
}
