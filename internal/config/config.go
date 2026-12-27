// Package config loads runtime configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// MaxAPIRateLimit is the highest accepted API_RATE_LIMIT. One million requests
// per hour gives an exact refill interval of 3.6 ms per token, so the
// limiter's bucket capacity equals the limit.
const MaxAPIRateLimit = 1_000_000

// readFile reads SMTP_PASSWORD_FILE and TELEGRAM_BOT_TOKEN_FILE; tests replace it.
var readFile = os.ReadFile

// SMTPTLS is the transport security of the SMTP connection.
type SMTPTLS string

const (
	// SMTPStartTLS connects in plain text and upgrades with STARTTLS (usually port 587).
	SMTPStartTLS SMTPTLS = "starttls"
	// SMTPImplicitTLS wraps the connection in TLS from the start (usually port 465).
	SMTPImplicitTLS SMTPTLS = "tls"
	// SMTPNoTLS sends everything unencrypted (a local relay; usually port 25).
	SMTPNoTLS SMTPTLS = "none"
)

// SMTP is the outgoing mail server configuration.
type SMTP struct {
	// Host is the server name (SMTP_HOST); empty turns email off.
	Host string
	// Port is the server port (SMTP_PORT, default by TLS mode: 587, 465 or 25).
	Port int
	// TLS is the transport security (SMTP_TLS: starttls|tls|none, default starttls).
	TLS SMTPTLS
	// Username and Password are the optional login (SMTP_USERNAME, SMTP_PASSWORD
	// or SMTP_PASSWORD_FILE). The password is never logged.
	Username string
	Password string
	// From is the sender address as given (SMTP_FROM, required with SMTP_HOST);
	// it parses with net/mail.ParseAddress.
	From string
}

// Enabled reports whether an SMTP server is configured.
func (s SMTP) Enabled() bool { return s.Host != "" }

// Config is the process configuration.
type Config struct {
	// DatabaseURL is the PostgreSQL connection string (DATABASE_URL, required).
	DatabaseURL string
	// ListenAddr is the HTTP listen address (LISTEN_ADDR, default ":8080").
	ListenAddr string
	// LogLevel is the minimum log level (LOG_LEVEL: debug|info|warn|error, default info).
	LogLevel slog.Level
	// BaseURL is the public URL of the app (BASE_URL, default http://localhost:8080),
	// used for links and to decide whether cookies are Secure.
	BaseURL *url.URL
	// DataDir holds uploaded files (DATA_DIR, default ./data).
	DataDir string
	// MaxUploadMB caps one uploaded file (MAX_UPLOAD_MB, 1–1024, default 25).
	MaxUploadMB int
	// APIRateLimit is the number of API-key requests per hour and user
	// (API_RATE_LIMIT, 0–1000000, default 5000; 0 turns the limit off).
	APIRateLimit int
	// WebhookAllowPrivate lets webhooks target loopback and private networks
	// (WEBHOOK_ALLOW_PRIVATE: true|false, default true). Link-local and
	// metadata addresses are blocked either way.
	WebhookAllowPrivate bool
	// NotificationAllowPrivate lets people's notification channels (Discord,
	// ntfy, Slack-compatible and generic webhooks) target loopback and private
	// networks (NOTIFICATION_ALLOW_PRIVATE: true|false, default false). Unlike
	// webhooks, channels are set up by every member, so the default is closed.
	NotificationAllowPrivate bool
	// TrustedProxies lists the addresses and CIDR ranges of reverse proxies whose
	// X-Forwarded-For header is believed (TRUSTED_PROXIES, comma-separated, default
	// empty: the header is ignored). A bare address means a single host; host bits
	// of a range are cleared.
	TrustedProxies []netip.Prefix
	// SMTP is the outgoing mail server; email is off when SMTP.Host is empty.
	SMTP SMTP
	// TelegramBotToken is the token of the instance's Telegram bot
	// (TELEGRAM_BOT_TOKEN or TELEGRAM_BOT_TOKEN_FILE); the bot is off when it
	// is empty. The token is never logged.
	TelegramBotToken string
	// SecretKeyFile is the path of the instance's secret key file
	// (SECRET_KEY_FILE). Load does not read it.
	SecretKeyFile string
}

// Load reads the configuration through getenv (os.Getenv in production).
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		DatabaseURL:   getenv("DATABASE_URL"),
		ListenAddr:    getenv("LISTEN_ADDR"),
		LogLevel:      slog.LevelInfo,
		SecretKeyFile: getenv("SECRET_KEY_FILE"),
	}
	if cfg.DatabaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = ":8080"
	}
	if lvl := getenv("LOG_LEVEL"); lvl != "" {
		if err := cfg.LogLevel.UnmarshalText([]byte(lvl)); err != nil {
			return Config{}, fmt.Errorf("LOG_LEVEL: unknown level %q", lvl)
		}
	}
	base, err := parseBaseURL(getenv("BASE_URL"))
	if err != nil {
		return Config{}, err
	}
	cfg.BaseURL = base
	cfg.DataDir = getenv("DATA_DIR")
	if cfg.DataDir == "" {
		cfg.DataDir = "./data"
	}
	cfg.MaxUploadMB = 25
	if v := getenv("MAX_UPLOAD_MB"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1024 {
			return Config{}, fmt.Errorf("MAX_UPLOAD_MB: %q must be a number of megabytes from 1 to 1024", v)
		}
		cfg.MaxUploadMB = n
	}
	cfg.APIRateLimit = 5000
	if v := getenv("API_RATE_LIMIT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > MaxAPIRateLimit {
			return Config{}, fmt.Errorf("API_RATE_LIMIT must be a whole number from 0 to %d", MaxAPIRateLimit)
		}
		cfg.APIRateLimit = n
	}
	cfg.WebhookAllowPrivate = true
	switch v := getenv("WEBHOOK_ALLOW_PRIVATE"); v {
	case "", "true":
	case "false":
		cfg.WebhookAllowPrivate = false
	default:
		return Config{}, errors.New("WEBHOOK_ALLOW_PRIVATE must be true or false")
	}
	switch v := getenv("NOTIFICATION_ALLOW_PRIVATE"); v {
	case "", "false":
	case "true":
		cfg.NotificationAllowPrivate = true
	default:
		return Config{}, errors.New("NOTIFICATION_ALLOW_PRIVATE must be true or false")
	}
	if v := getenv("TRUSTED_PROXIES"); v != "" {
		cfg.TrustedProxies, err = parseTrustedProxies(v)
		if err != nil {
			return Config{}, err
		}
	}
	cfg.SMTP, err = parseSMTP(getenv)
	if err != nil {
		return Config{}, err
	}
	cfg.TelegramBotToken, err = parseTelegramToken(getenv)
	if err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// parseTelegramToken reads the bot token from TELEGRAM_BOT_TOKEN or from the
// file named by TELEGRAM_BOT_TOKEN_FILE. Errors never repeat the token.
func parseTelegramToken(getenv func(string) string) (string, error) {
	token, file := getenv("TELEGRAM_BOT_TOKEN"), getenv("TELEGRAM_BOT_TOKEN_FILE")
	if file == "" {
		return token, nil
	}
	if token != "" {
		return "", errors.New("set TELEGRAM_BOT_TOKEN or TELEGRAM_BOT_TOKEN_FILE, not both")
	}
	b, err := readFile(file)
	if err != nil {
		return "", fmt.Errorf("TELEGRAM_BOT_TOKEN_FILE: %w", err)
	}
	if token = trimNewline(string(b)); token == "" {
		return "", errors.New("TELEGRAM_BOT_TOKEN_FILE: the file is empty")
	}
	return token, nil
}

// trimNewline removes one trailing newline, as editors and `echo` add it; it
// is not part of a secret.
func trimNewline(s string) string {
	if rest, ok := strings.CutSuffix(s, "\n"); ok {
		return strings.TrimSuffix(rest, "\r")
	}
	return s
}

// parseSMTP reads the SMTP_* variables. Without SMTP_HOST email is off and any
// other SMTP_* variable is an error, so a forgotten host is not silently ignored.
func parseSMTP(getenv func(string) string) (SMTP, error) {
	host := getenv("SMTP_HOST")
	if host == "" {
		for _, name := range []string{"SMTP_TLS", "SMTP_PORT", "SMTP_USERNAME", "SMTP_PASSWORD", "SMTP_PASSWORD_FILE", "SMTP_FROM"} {
			if getenv(name) != "" {
				return SMTP{}, fmt.Errorf("%s is set but SMTP_HOST is empty", name)
			}
		}
		return SMTP{}, nil
	}
	s := SMTP{Host: host, TLS: SMTPStartTLS, Username: getenv("SMTP_USERNAME"), Password: getenv("SMTP_PASSWORD"), From: getenv("SMTP_FROM")}
	switch v := SMTPTLS(getenv("SMTP_TLS")); v {
	case "":
	case SMTPStartTLS, SMTPImplicitTLS, SMTPNoTLS:
		s.TLS = v
	default:
		return SMTP{}, errors.New("SMTP_TLS must be starttls, tls or none")
	}
	switch s.TLS {
	case SMTPImplicitTLS:
		s.Port = 465
	case SMTPNoTLS:
		s.Port = 25
	default:
		s.Port = 587
	}
	if v := getenv("SMTP_PORT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 65535 {
			return SMTP{}, errors.New("SMTP_PORT must be a port number from 1 to 65535")
		}
		s.Port = n
	}
	if s.From == "" {
		return SMTP{}, errors.New("SMTP_FROM is required when SMTP_HOST is set")
	}
	// The sender uses the bare address; a quoted local part such as "a b"
	// loses its quotes there and is refused too.
	if a, err := mail.ParseAddress(s.From); err != nil || !bareParses(a.Address) {
		return SMTP{}, fmt.Errorf("SMTP_FROM: %q is not an email address", s.From)
	}
	if file := getenv("SMTP_PASSWORD_FILE"); file != "" {
		if s.Password != "" {
			return SMTP{}, errors.New("set SMTP_PASSWORD or SMTP_PASSWORD_FILE, not both")
		}
		b, err := readFile(file)
		if err != nil {
			return SMTP{}, fmt.Errorf("SMTP_PASSWORD_FILE: %w", err)
		}
		s.Password = trimNewline(string(b))
	}
	if (s.Username == "") != (s.Password == "") {
		return SMTP{}, errors.New("SMTP_USERNAME and SMTP_PASSWORD go together")
	}
	if s.TLS == SMTPNoTLS && s.Username != "" {
		return SMTP{}, errors.New("SMTP_TLS=none cannot be used with SMTP_USERNAME: credentials would be sent unencrypted")
	}
	return s, nil
}

// parseTrustedProxies splits a comma-separated list of IP addresses and CIDR ranges.
func parseTrustedProxies(raw string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		bad := fmt.Errorf("TRUSTED_PROXIES: %q is not an IP address or CIDR range", item)
		p, err := netip.ParsePrefix(item)
		if err != nil {
			a, aerr := netip.ParseAddr(item)
			if aerr != nil || a.Zone() != "" {
				return nil, bad
			}
			// An IPv4-mapped IPv6 address is the same host as its IPv4 form.
			a = a.Unmap()
			p = netip.PrefixFrom(a, a.BitLen())
		}
		// Peers are unmapped before matching, so a mapped range must be IPv4.
		if p.Addr().Is4In6() {
			if p.Bits() < 96 {
				return nil, bad
			}
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

func parseBaseURL(raw string) (*url.URL, error) {
	if raw == "" {
		raw = "http://localhost:8080"
	}
	u, err := url.Parse(raw)
	bad := err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != ""
	if bad {
		return nil, fmt.Errorf("BASE_URL: %q must be an absolute http(s) URL without a path", raw)
	}
	// Normalize so it compares equal to the browser's Origin header.
	u.Scheme = strings.ToLower(u.Scheme)
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		port = ""
	}
	u.Host = host
	if port != "" {
		u.Host = net.JoinHostPort(host, port)
	}
	u.Path = ""
	return u, nil
}

// bareParses reports whether an address without its display name is still a
// valid address on its own.
func bareParses(addr string) bool {
	_, err := mail.ParseAddress(addr)
	return err == nil
}
