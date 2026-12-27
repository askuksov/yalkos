package config

import (
	"errors"
	"log/slog"
	"net/netip"
	"os"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(env(map[string]string{"DATABASE_URL": "postgres://x"}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.DatabaseURL != "postgres://x" {
		t.Errorf("DatabaseURL = %q", cfg.DatabaseURL)
	}
	if cfg.ListenAddr != ":8080" {
		t.Errorf("ListenAddr = %q, want :8080", cfg.ListenAddr)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v, want info", cfg.LogLevel)
	}
}

func TestLoadOverrides(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		"DATABASE_URL": "postgres://x",
		"LISTEN_ADDR":  "127.0.0.1:9000",
		"LOG_LEVEL":    "debug",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ListenAddr != "127.0.0.1:9000" {
		t.Errorf("ListenAddr = %q", cfg.ListenAddr)
	}
	if cfg.LogLevel != slog.LevelDebug {
		t.Errorf("LogLevel = %v, want debug", cfg.LogLevel)
	}
}

func TestLoadMissingDatabaseURL(t *testing.T) {
	_, err := Load(env(nil))
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL is required") {
		t.Fatalf("err = %v, want DATABASE_URL is required", err)
	}
}

func TestLoadInvalidLogLevel(t *testing.T) {
	_, err := Load(env(map[string]string{"DATABASE_URL": "postgres://x", "LOG_LEVEL": "loud"}))
	if err == nil || !strings.Contains(err.Error(), `LOG_LEVEL: unknown level "loud"`) {
		t.Fatalf("err = %v, want LOG_LEVEL unknown level", err)
	}
}

func TestBaseURLDefaultAndValidation(t *testing.T) {
	cfg, err := Load(env(map[string]string{"DATABASE_URL": "postgres://x"}))
	if err != nil || cfg.BaseURL.String() != "http://localhost:8080" {
		t.Fatalf("default BaseURL = %v, err %v", cfg.BaseURL, err)
	}
	cfg, err = Load(env(map[string]string{"DATABASE_URL": "postgres://x", "BASE_URL": "https://app.yalkos.com/"}))
	if err != nil || cfg.BaseURL.String() != "https://app.yalkos.com" {
		t.Errorf("https BaseURL = %v, err %v", cfg.BaseURL, err)
	}
	for _, bad := range []string{"ftp://x", "localhost", "https://x/path", "http://"} {
		_, err := Load(env(map[string]string{"DATABASE_URL": "postgres://x", "BASE_URL": bad}))
		if err == nil || !strings.Contains(err.Error(), "BASE_URL") {
			t.Errorf("%q: err = %v, want BASE_URL error", bad, err)
		}
	}
}

func TestBaseURLNormalized(t *testing.T) {
	cases := map[string]string{
		"HTTP://LOCALHOST:8080":       "http://localhost:8080",
		"https://App.Yalkos.com:443/": "https://app.yalkos.com",
		"http://localhost:80":         "http://localhost",
	}
	for in, want := range cases {
		cfg, err := Load(env(map[string]string{"DATABASE_URL": "postgres://x", "BASE_URL": in}))
		if err != nil || cfg.BaseURL.String() != want {
			t.Errorf("%q → %v (err %v), want %q", in, cfg.BaseURL, err, want)
		}
	}
	if _, err := Load(env(map[string]string{"DATABASE_URL": "postgres://x", "BASE_URL": "https://u:p@x.io"})); err == nil {
		t.Error("userinfo in BASE_URL accepted")
	}
}

func TestAPIRateLimitConfig(t *testing.T) {
	cfg, err := Load(env(map[string]string{"DATABASE_URL": "postgres://x"}))
	if err != nil || cfg.APIRateLimit != 5000 {
		t.Fatalf("default = %d, %v; want 5000", cfg.APIRateLimit, err)
	}
	for _, tc := range []struct {
		val  string
		want int
	}{{"0", 0}, {"120", 120}, {"1000000", 1000000}} {
		t.Run("accept "+tc.val, func(t *testing.T) {
			cfg, err := Load(env(map[string]string{"DATABASE_URL": "postgres://x", "API_RATE_LIMIT": tc.val}))
			if err != nil || cfg.APIRateLimit != tc.want {
				t.Errorf("%q = %d, %v; want %d", tc.val, cfg.APIRateLimit, err, tc.want)
			}
		})
	}
	for _, v := range []string{"-1", "abc", "1.5", "1000001", "99999999999999999999"} {
		t.Run("reject "+v, func(t *testing.T) {
			_, err := Load(env(map[string]string{"DATABASE_URL": "postgres://x", "API_RATE_LIMIT": v}))
			if err == nil || err.Error() != "API_RATE_LIMIT must be a whole number from 0 to 1000000" {
				t.Errorf("%q: err = %v", v, err)
			}
		})
	}
}

func TestLoadWebhookAllowPrivate(t *testing.T) {
	load := func(v string, set bool) (Config, error) {
		m := map[string]string{"DATABASE_URL": "postgres://x"}
		if set {
			m["WEBHOOK_ALLOW_PRIVATE"] = v
		}
		return Load(env(m))
	}
	for _, tc := range []struct {
		name string
		val  string
		set  bool
		want bool
	}{
		{"unset", "", false, true},
		{"true", "true", true, true},
		{"false", "false", true, false},
	} {
		cfg, err := load(tc.val, tc.set)
		if err != nil {
			t.Fatalf("%s: Load: %v", tc.name, err)
		}
		if cfg.WebhookAllowPrivate != tc.want {
			t.Errorf("%s: WebhookAllowPrivate = %v, want %v", tc.name, cfg.WebhookAllowPrivate, tc.want)
		}
	}
	for _, bad := range []string{"yes", "1", "FALSE", ""} {
		_, err := load(bad, bad != "")
		if bad == "" {
			// Positive control: an empty value is the same as unset.
			if err != nil {
				t.Errorf("empty value: %v, want no error", err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "WEBHOOK_ALLOW_PRIVATE must be true or false") {
			t.Errorf("%q: err = %v, want WEBHOOK_ALLOW_PRIVATE must be true or false", bad, err)
		}
	}
}

func TestLoadNotificationAllowPrivate(t *testing.T) {
	load := func(v string, set bool) (Config, error) {
		m := map[string]string{"DATABASE_URL": "postgres://x"}
		if set {
			m["NOTIFICATION_ALLOW_PRIVATE"] = v
		}
		return Load(env(m))
	}
	for _, tc := range []struct {
		name string
		val  string
		set  bool
		want bool
	}{
		{"unset", "", false, false},
		{"empty", "", true, false},
		{"true", "true", true, true},
		{"false", "false", true, false},
	} {
		cfg, err := load(tc.val, tc.set)
		if err != nil {
			t.Fatalf("%s: Load: %v", tc.name, err)
		}
		if cfg.NotificationAllowPrivate != tc.want {
			t.Errorf("%s: NotificationAllowPrivate = %v, want %v", tc.name, cfg.NotificationAllowPrivate, tc.want)
		}
	}
	for _, bad := range []string{"yes", "1", "TRUE"} {
		if _, err := load(bad, true); err == nil || !strings.Contains(err.Error(), "NOTIFICATION_ALLOW_PRIVATE must be true or false") {
			t.Errorf("%q: err = %v, want NOTIFICATION_ALLOW_PRIVATE must be true or false", bad, err)
		}
	}
}

func TestTrustedProxies(t *testing.T) {
	load := func(v string) (Config, error) {
		return Load(env(map[string]string{"DATABASE_URL": "postgres://x", "TRUSTED_PROXIES": v}))
	}
	pfx := func(ss ...string) []netip.Prefix {
		var out []netip.Prefix
		for _, s := range ss {
			out = append(out, netip.MustParsePrefix(s))
		}
		return out
	}
	for _, tc := range []struct {
		name string
		val  string
		want []netip.Prefix
	}{
		{"empty", "", nil},
		{"two ranges", "172.16.0.0/12, 192.168.0.0/16", pfx("172.16.0.0/12", "192.168.0.0/16")},
		{"bare address", "10.0.0.1", pfx("10.0.0.1/32")},
		{"ipv6", "fd00::/8,::1", pfx("fd00::/8", "::1/128")},
		{"host bits masked", "172.18.0.5/12", pfx("172.16.0.0/12")},
		{"mapped address", "::ffff:10.0.0.1", pfx("10.0.0.1/32")},
		{"mapped range", "::ffff:10.0.0.0/104", pfx("10.0.0.0/8")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := load(tc.val)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if len(cfg.TrustedProxies) != len(tc.want) {
				t.Fatalf("TrustedProxies = %v, want %v", cfg.TrustedProxies, tc.want)
			}
			for i, p := range tc.want {
				if cfg.TrustedProxies[i] != p {
					t.Errorf("TrustedProxies[%d] = %v, want %v", i, cfg.TrustedProxies[i], p)
				}
			}
		})
	}
	for _, tc := range []struct{ val, item string }{
		{"10.0.0.0/8,nope", "nope"},
		{"10.0.0.0/33", "10.0.0.0/33"},
		{",", ""},
		{"fe80::1%eth0", "fe80::1%eth0"},
		{"::ffff:10.0.0.0/64", "::ffff:10.0.0.0/64"},
	} {
		t.Run("reject "+tc.val, func(t *testing.T) {
			_, err := load(tc.val)
			want := `TRUSTED_PROXIES: "` + tc.item + `" is not an IP address or CIDR range`
			if err == nil || err.Error() != want {
				t.Errorf("err = %v, want %s", err, want)
			}
		})
	}
}

func TestLoadSMTP(t *testing.T) {
	const host, from = "mail.example.com", "yalkos@example.com"
	prev := readFile
	t.Cleanup(func() { readFile = prev })
	readFile = func(name string) ([]byte, error) {
		switch name {
		case "/run/secrets/x":
			return []byte("s3cret\n"), nil
		case "/run/secrets/crlf":
			return []byte("s3cret\r\n"), nil
		case "/run/secrets/cr":
			return []byte("s3cret\r"), nil
		case "/run/secrets/two":
			return []byte("s3cret\n\n"), nil
		}
		return nil, errors.New("open " + name + ": no such file or directory")
	}
	for _, tc := range []struct {
		name string
		env  map[string]string
		want SMTP
		err  string
	}{
		{name: "off", env: map[string]string{}, want: SMTP{}},
		{
			name: "defaults",
			env:  map[string]string{"SMTP_HOST": host, "SMTP_FROM": from},
			want: SMTP{Host: host, Port: 587, TLS: SMTPStartTLS, From: from},
		},
		{
			name: "implicit tls port",
			env:  map[string]string{"SMTP_HOST": host, "SMTP_FROM": from, "SMTP_TLS": "tls"},
			want: SMTP{Host: host, Port: 465, TLS: SMTPImplicitTLS, From: from},
		},
		{
			name: "no tls port",
			env:  map[string]string{"SMTP_HOST": host, "SMTP_FROM": from, "SMTP_TLS": "none"},
			want: SMTP{Host: host, Port: 25, TLS: SMTPNoTLS, From: from},
		},
		{
			name: "explicit port wins",
			env:  map[string]string{"SMTP_HOST": host, "SMTP_FROM": from, "SMTP_TLS": "tls", "SMTP_PORT": "2525"},
			want: SMTP{Host: host, Port: 2525, TLS: SMTPImplicitTLS, From: from},
		},
		{
			name: "from with display name kept as given",
			env:  map[string]string{"SMTP_HOST": host, "SMTP_FROM": "Yalkos <yalkos@example.com>"},
			want: SMTP{Host: host, Port: 587, TLS: SMTPStartTLS, From: "Yalkos <yalkos@example.com>"},
		},
		{
			name: "credentials",
			env:  map[string]string{"SMTP_HOST": host, "SMTP_FROM": from, "SMTP_USERNAME": "u", "SMTP_PASSWORD": "p"},
			want: SMTP{Host: host, Port: 587, TLS: SMTPStartTLS, Username: "u", Password: "p", From: from},
		},
		{
			name: "password file",
			env:  map[string]string{"SMTP_HOST": host, "SMTP_FROM": from, "SMTP_USERNAME": "u", "SMTP_PASSWORD_FILE": "/run/secrets/x"},
			want: SMTP{Host: host, Port: 587, TLS: SMTPStartTLS, Username: "u", Password: "s3cret", From: from},
		},
		{
			name: "password file crlf",
			env:  map[string]string{"SMTP_HOST": host, "SMTP_FROM": from, "SMTP_USERNAME": "u", "SMTP_PASSWORD_FILE": "/run/secrets/crlf"},
			want: SMTP{Host: host, Port: 587, TLS: SMTPStartTLS, Username: "u", Password: "s3cret", From: from},
		},
		{
			name: "password file trims one newline only",
			env:  map[string]string{"SMTP_HOST": host, "SMTP_FROM": from, "SMTP_USERNAME": "u", "SMTP_PASSWORD_FILE": "/run/secrets/two"},
			want: SMTP{Host: host, Port: 587, TLS: SMTPStartTLS, Username: "u", Password: "s3cret\n", From: from},
		},
		{
			name: "password file keeps lone carriage return",
			env:  map[string]string{"SMTP_HOST": host, "SMTP_FROM": from, "SMTP_USERNAME": "u", "SMTP_PASSWORD_FILE": "/run/secrets/cr"},
			want: SMTP{Host: host, Port: 587, TLS: SMTPStartTLS, Username: "u", Password: "s3cret\r", From: from},
		},
		{name: "bad tls", env: map[string]string{"SMTP_HOST": host, "SMTP_FROM": from, "SMTP_TLS": "ssl"}, err: "SMTP_TLS must be starttls, tls or none"},
		{name: "port zero", env: map[string]string{"SMTP_HOST": host, "SMTP_FROM": from, "SMTP_PORT": "0"}, err: "SMTP_PORT must be a port number from 1 to 65535"},
		{name: "port too big", env: map[string]string{"SMTP_HOST": host, "SMTP_FROM": from, "SMTP_PORT": "70000"}, err: "SMTP_PORT must be a port number from 1 to 65535"},
		{name: "port not a number", env: map[string]string{"SMTP_HOST": host, "SMTP_FROM": from, "SMTP_PORT": "abc"}, err: "SMTP_PORT must be a port number from 1 to 65535"},
		{name: "from missing", env: map[string]string{"SMTP_HOST": host}, err: "SMTP_FROM is required when SMTP_HOST is set"},
		{name: "from invalid", env: map[string]string{"SMTP_HOST": host, "SMTP_FROM": "not an address"}, err: `SMTP_FROM: "not an address" is not an email address`},
		{name: "from with quoted spaces", env: map[string]string{"SMTP_HOST": host, "SMTP_FROM": `"a b"@example.com`}, err: `SMTP_FROM: "\"a b\"@example.com" is not an email address`},
		{name: "username without password", env: map[string]string{"SMTP_HOST": host, "SMTP_FROM": from, "SMTP_USERNAME": "u"}, err: "SMTP_USERNAME and SMTP_PASSWORD go together"},
		{name: "password without username", env: map[string]string{"SMTP_HOST": host, "SMTP_FROM": from, "SMTP_PASSWORD": "p"}, err: "SMTP_USERNAME and SMTP_PASSWORD go together"},
		{
			name: "credentials without tls",
			env:  map[string]string{"SMTP_HOST": host, "SMTP_FROM": from, "SMTP_TLS": "none", "SMTP_USERNAME": "u", "SMTP_PASSWORD": "p"},
			err:  "SMTP_TLS=none cannot be used with SMTP_USERNAME: credentials would be sent unencrypted",
		},
		{
			name: "password and file",
			env:  map[string]string{"SMTP_HOST": host, "SMTP_FROM": from, "SMTP_USERNAME": "u", "SMTP_PASSWORD": "p", "SMTP_PASSWORD_FILE": "/run/secrets/x"},
			err:  "set SMTP_PASSWORD or SMTP_PASSWORD_FILE, not both",
		},
		{
			name: "password file unreadable",
			env:  map[string]string{"SMTP_HOST": host, "SMTP_FROM": from, "SMTP_USERNAME": "u", "SMTP_PASSWORD_FILE": "/run/secrets/missing"},
			err:  "SMTP_PASSWORD_FILE: open /run/secrets/missing: no such file or directory",
		},
		{name: "port without host", env: map[string]string{"SMTP_PORT": "25"}, err: "SMTP_PORT is set but SMTP_HOST is empty"},
		{name: "tls without host", env: map[string]string{"SMTP_TLS": "tls", "SMTP_PORT": "25"}, err: "SMTP_TLS is set but SMTP_HOST is empty"},
		{name: "from without host", env: map[string]string{"SMTP_FROM": from}, err: "SMTP_FROM is set but SMTP_HOST is empty"},
		{name: "password file without host", env: map[string]string{"SMTP_PASSWORD_FILE": "/run/secrets/x", "SMTP_FROM": from}, err: "SMTP_PASSWORD_FILE is set but SMTP_HOST is empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := map[string]string{"DATABASE_URL": "postgres://x"}
			for k, v := range tc.env {
				e[k] = v
			}
			cfg, err := Load(env(e))
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want containing %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.SMTP != tc.want {
				t.Errorf("SMTP = %+v, want %+v", cfg.SMTP, tc.want)
			}
			if got, want := cfg.SMTP.Enabled(), tc.want.Host != ""; got != want {
				t.Errorf("Enabled() = %v, want %v", got, want)
			}
		})
	}
}

func TestTelegramToken(t *testing.T) {
	cfg, err := Load(env(map[string]string{"DATABASE_URL": "postgres://x"}))
	if err != nil || cfg.TelegramBotToken != "" {
		t.Fatalf("token = %q, err %v, want the bot off", cfg.TelegramBotToken, err)
	}
	cfg, err = Load(env(map[string]string{"DATABASE_URL": "postgres://x", "TELEGRAM_BOT_TOKEN": "123:abc"}))
	if err != nil || cfg.TelegramBotToken != "123:abc" {
		t.Fatalf("token = %q, err %v", cfg.TelegramBotToken, err)
	}
}

func TestTelegramTokenFile(t *testing.T) {
	prev := readFile
	t.Cleanup(func() { readFile = prev })
	readFile = func(name string) ([]byte, error) {
		switch name {
		case "/run/secrets/token":
			return []byte("123:abc\n"), nil
		case "/run/secrets/crlf":
			return []byte("123:abc\r\n"), nil
		case "/run/secrets/two":
			return []byte("123:abc\n\n"), nil
		case "/run/secrets/empty":
			return []byte("\n"), nil
		}
		return nil, errors.New("open " + name + ": no such file or directory")
	}
	for _, tc := range []struct{ file, want, err string }{
		{file: "/run/secrets/token", want: "123:abc"},
		{file: "/run/secrets/crlf", want: "123:abc"},
		{file: "/run/secrets/two", want: "123:abc\n"},
		{file: "/run/secrets/empty", err: "TELEGRAM_BOT_TOKEN_FILE: the file is empty"},
		{file: "/run/secrets/missing", err: "TELEGRAM_BOT_TOKEN_FILE: open /run/secrets/missing"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			cfg, err := Load(env(map[string]string{"DATABASE_URL": "postgres://x", "TELEGRAM_BOT_TOKEN_FILE": tc.file}))
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want containing %q", err, tc.err)
				}
				return
			}
			if err != nil || cfg.TelegramBotToken != tc.want {
				t.Errorf("token = %q, err %v, want %q", cfg.TelegramBotToken, err, tc.want)
			}
		})
	}
}

func TestTelegramTokenAndFileConflict(t *testing.T) {
	prev := readFile
	t.Cleanup(func() { readFile = prev })
	readFile = func(string) ([]byte, error) { return []byte("123:abc"), nil }
	_, err := Load(env(map[string]string{
		"DATABASE_URL": "postgres://x", "TELEGRAM_BOT_TOKEN": "123:abc", "TELEGRAM_BOT_TOKEN_FILE": "/run/secrets/token",
	}))
	if err == nil || err.Error() != "set TELEGRAM_BOT_TOKEN or TELEGRAM_BOT_TOKEN_FILE, not both" {
		t.Fatalf("err = %v", err)
	}
	if err != nil && strings.Contains(err.Error(), "123:abc") {
		t.Errorf("the error shows the token: %v", err)
	}
}

func TestLoadSecretKeyFile(t *testing.T) {
	prev := readFile
	t.Cleanup(func() { readFile = prev })
	readFile = func(name string) ([]byte, error) {
		t.Errorf("Load read %s", name)
		return nil, os.ErrNotExist
	}
	for _, path := range []string{"", "/x"} {
		env := map[string]string{"DATABASE_URL": "postgres://x", "SECRET_KEY_FILE": path}
		cfg, err := Load(func(k string) string { return env[k] })
		if err != nil {
			t.Fatal(err)
		}
		if cfg.SecretKeyFile != path {
			t.Errorf("SecretKeyFile = %q, want %q", cfg.SecretKeyFile, path)
		}
	}
}
