package auth

import (
	"regexp"
	"testing"
)

func TestNewRecoveryCodes(t *testing.T) {
	format := regexp.MustCompile(`^[A-HJKMNP-Z2-9]{5}-[A-HJKMNP-Z2-9]{5}$`)
	codes := NewRecoveryCodes()
	if len(codes) != 10 {
		t.Fatalf("got %d codes, want 10", len(codes))
	}
	seen := map[string]bool{}
	for _, c := range codes {
		if !format.MatchString(c) {
			t.Errorf("bad format %q", c)
		}
		if seen[c] {
			t.Errorf("duplicate %q", c)
		}
		seen[c] = true
		if _, ok := NormalizeRecoveryCode(c); !ok {
			t.Errorf("generated code %q does not normalize", c)
		}
	}
}

func TestNormalizeRecoveryCode(t *testing.T) {
	for _, in := range []string{"abcde-fghjk", " ABCDE FGHJK ", "ABCDEFGHJK"} {
		if got, ok := NormalizeRecoveryCode(in); !ok || got != "ABCDEFGHJK" {
			t.Errorf("NormalizeRecoveryCode(%q) = %q, %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "ABCDE-FGHJ", "ABCDE-FGHJ0", "ABCDE-FGHJKM", "ABCDE-FGHJ_"} {
		if got, ok := NormalizeRecoveryCode(in); ok {
			t.Errorf("NormalizeRecoveryCode(%q) = %q, true; want false", in, got)
		}
	}
}
