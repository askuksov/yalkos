package app

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/askuksov/yalkos/internal/notify/telegram"
)

const testBotToken = "424242:AAH-secret_token"

func TestStartTelegramBot(t *testing.T) {
	status, reply := http.StatusOK, `{"ok":true,"result":{"username":"yalkos_bot"}}`
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(api.Close)
	opts := telegram.Options{BaseURL: api.URL, AllowPrivate: true}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))

	if bot, name := startTelegramBot(context.Background(), "", opts, logger); bot != nil || name != "" {
		t.Errorf("without a token: %v %q", bot, name)
	}
	if bot, name := startTelegramBot(context.Background(), testBotToken, opts, logger); bot == nil || name != "yalkos_bot" {
		t.Errorf("with a token: %v %q", bot, name)
	}

	// A token Telegram refuses leaves the bot off, with a warning that does not show it.
	status, reply = http.StatusUnauthorized, `{"ok":false,"error_code":401,"description":"Unauthorized"}`
	logs.Reset()
	if bot, name := startTelegramBot(context.Background(), testBotToken, opts, logger); bot != nil || name != "" {
		t.Errorf("with a refused token: %v %q", bot, name)
	}
	out := logs.String()
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "401") {
		t.Errorf("no warning:\n%s", out)
	}
	for _, secret := range []string{testBotToken, "AAH-secret", api.URL} {
		if strings.Contains(out, secret) {
			t.Errorf("the log shows %q:\n%s", secret, out)
		}
	}
}
