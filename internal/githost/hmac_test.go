package githost_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/askuksov/yalkos/internal/githost"
)

func TestVerifyHMAC(t *testing.T) {
	body := []byte(`{"a":1}`)
	sign := func(secret string) string {
		m := hmac.New(sha256.New, []byte(secret))
		m.Write(body)
		return hex.EncodeToString(m.Sum(nil))
	}
	cases := []struct {
		name, secret, header string
		want                 bool
	}{
		{"valid", "s3cret", "sha256=" + sign("s3cret"), true},
		{"wrong secret", "s3cret", "sha256=" + sign("other"), false},
		{"missing prefix", "s3cret", sign("s3cret"), false},
		{"bad hex", "s3cret", "sha256=zz" + sign("s3cret")[2:], false},
		{"empty secret", "", "sha256=" + sign(""), false},
		{"empty header", "s3cret", "", false},
		{"prefix only", "s3cret", "sha256=", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := githost.VerifyHMAC(c.secret, c.header, body); got != c.want {
				t.Fatalf("VerifyHMAC = %v, want %v", got, c.want)
			}
		})
	}
}
