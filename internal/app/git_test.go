package app_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"testing"
	"time"

	"github.com/askuksov/yalkos/db"
	"github.com/askuksov/yalkos/internal/config"
	"github.com/askuksov/yalkos/internal/domain/account"
	"github.com/askuksov/yalkos/internal/domain/gitlink"
	"github.com/askuksov/yalkos/internal/domain/issue"
	"github.com/askuksov/yalkos/internal/domain/project"
	"github.com/askuksov/yalkos/internal/store"
	"github.com/askuksov/yalkos/internal/testdb"
)

func TestGitHookEndToEnd(t *testing.T) {
	url, pool := testdb.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := store.Migrate(ctx, pool, db.Migrations()); err != nil {
		t.Fatal(err)
	}
	accounts := account.New(pool, time.Now, "http://localhost:8080")
	_ = accounts.RefreshSetupCode(ctx)
	owner, _, err := accounts.Setup(ctx, account.SetupInput{Code: accounts.SetupCode(), WorkspaceName: "W", Name: "O",
		Email: "o@example.com", Password: "owner-password"}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	projects := project.New(pool, time.Now)
	p, err := projects.Create(ctx, owner, project.CreateInput{Key: "APP", Name: "App"})
	if err != nil {
		t.Fatal(err)
	}
	i, err := issue.New(pool, projects, time.Now).Create(ctx, owner, issue.CreateInput{ProjectID: &p.ID, Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	conn, secret, err := gitlink.New(pool, gitlink.Options{}).Create(ctx, owner, gitlink.CreateInput{Name: "f", Provider: gitlink.ProviderForgejo})
	if err != nil {
		t.Fatal(err)
	}

	s := start(ctx, t, config.Config{DatabaseURL: url, ListenAddr: "127.0.0.1:0", DataDir: t.TempDir()})
	body := []byte(`{"ref":"refs/heads/app-1-e2e","after":"abc","commits":[],"repository":{"id":9,"full_name":"o/r","html_url":"https://f.test/o/r"}}`)
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	req, _ := http.NewRequest(http.MethodPost, "http://"+s.addr+"/api/git/"+conn.ID.String(), bytes.NewReader(body))
	req.Header.Set("X-Forgejo-Delivery", "e2e-1")
	req.Header.Set("X-Forgejo-Event-Type", "push")
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(m.Sum(nil)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM git_links WHERE issue_id = $1`, i.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no branch link within 5s")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
