package auth

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// The parameters every authenticator app assumes by default (RFC 6238).
const (
	totpSecretLen = 20
	totpDigits    = 6
	totpModulus   = 1_000_000 // 10^totpDigits
	totpPeriod    = 30        // seconds per step
)

// NewTOTPSecret returns a random shared secret and its base32 form (no padding)
// for typing into an authenticator app.
func NewTOTPSecret() (raw []byte, b32 string) {
	raw = randBytes(totpSecretLen)
	return raw, base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)
}

// TOTPURI returns the otpauth URI that authenticator apps read from a QR code.
func TOTPURI(issuer, account, b32 string) string {
	// Apps do not read "+" as a space, so spaces are sent as %20.
	esc := func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
	return "otpauth://totp/" + esc(issuer) + ":" + esc(account) + "?secret=" + esc(b32) + "&issuer=" + esc(issuer)
}

// TOTPStep returns the number of the time step containing t.
func TOTPStep(t time.Time) int64 {
	return t.Unix() / totpPeriod
}

// TOTPCode returns the six-digit code of secret for a time step.
func TOTPCode(secret []byte, step int64) string {
	h := hmac.New(sha1.New, secret)
	_ = binary.Write(h, binary.BigEndian, uint64(step))
	sum := h.Sum(nil)
	// Dynamic truncation, RFC 4226 section 5.3.
	off := sum[len(sum)-1] & 0x0f
	n := binary.BigEndian.Uint32(sum[off:]) & 0x7fffffff
	return fmt.Sprintf("%0*d", totpDigits, n%totpModulus)
}

// VerifyTOTP checks code against the previous, current and next time step, to
// allow for clock drift. Spaces in the code are ignored. It returns the matched
// step only when it is later than lastStep, so a code cannot be used twice.
func VerifyTOTP(secret []byte, code string, now time.Time, lastStep int64) (step int64, ok bool) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != totpDigits || strings.Trim(code, "0123456789") != "" {
		return 0, false
	}
	cur := TOTPStep(now)
	for s := cur - 1; s <= cur+1; s++ {
		if subtle.ConstantTimeCompare([]byte(TOTPCode(secret, s)), []byte(code)) == 1 && s > lastStep {
			return s, true
		}
	}
	return 0, false
}
