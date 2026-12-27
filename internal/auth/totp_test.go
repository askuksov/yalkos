package auth

import (
	"encoding/base32"
	"net/url"
	"testing"
	"time"
)

var rfcSecret = []byte("12345678901234567890")

func TestTOTPRFCVectors(t *testing.T) {
	// RFC 6238 Appendix B, SHA1: the last six of the eight published digits.
	for unix, want := range map[int64]string{
		59:          "287082",
		1111111109:  "081804",
		1111111111:  "050471",
		1234567890:  "005924",
		2000000000:  "279037",
		20000000000: "353130",
	} {
		if got := TOTPCode(rfcSecret, TOTPStep(time.Unix(unix, 0))); got != want {
			t.Errorf("code at %d = %s, want %s", unix, got, want)
		}
	}
}

func TestVerifyWindow(t *testing.T) {
	now := time.Unix(1111111111, 0)
	cur := TOTPStep(now)
	for offset, want := range map[int64]bool{-2: false, -1: true, 0: true, 1: true, 2: false} {
		step, ok := VerifyTOTP(rfcSecret, TOTPCode(rfcSecret, cur+offset), now, 0)
		if ok != want || (ok && step != cur+offset) {
			t.Errorf("offset %d: step = %d, ok = %v", offset, step, ok)
		}
	}
	code := TOTPCode(rfcSecret, cur)
	for _, last := range []int64{cur, cur + 1} {
		if _, ok := VerifyTOTP(rfcSecret, code, now, last); ok {
			t.Errorf("accepted with last step %d, matched step %d", last, cur)
		}
	}
	if _, ok := VerifyTOTP(rfcSecret, code, now, cur-1); !ok {
		t.Error("rejected a step newer than the last one")
	}
	spaced := " " + code[:2] + " " + code[2:4] + " " + code[4:] + " "
	if _, ok := VerifyTOTP(rfcSecret, spaced, now, 0); !ok {
		t.Errorf("rejected %q", spaced)
	}
	for _, bad := range []string{"", code[:5], code + "0", code[:5] + "a"} {
		if _, ok := VerifyTOTP(rfcSecret, bad, now, 0); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestNewTOTPSecret(t *testing.T) {
	raw, b32 := NewTOTPSecret()
	if len(raw) != 20 || len(b32) != 32 {
		t.Fatalf("len(raw) = %d, len(b32) = %d", len(raw), len(b32))
	}
	dec, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(b32)
	if err != nil || string(dec) != string(raw) {
		t.Errorf("base32 does not decode back to the secret: %v", err)
	}
	if _, other := NewTOTPSecret(); other == b32 {
		t.Error("two secrets are equal")
	}
}

func TestTOTPURI(t *testing.T) {
	got := TOTPURI("Acme: R&D Team", "a+b@example.com", "ABC234")
	want := "otpauth://totp/Acme%3A%20R%26D%20Team:a%2Bb%40example.com?secret=ABC234&issuer=Acme%3A%20R%26D%20Team"
	if got != want {
		t.Errorf("TOTPURI = %s, want %s", got, want)
	}
	if _, err := url.Parse(got); err != nil {
		t.Error(err)
	}
}
