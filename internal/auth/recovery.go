package auth

import "strings"

const (
	// recoveryAlphabet leaves out 0, 1, I, L and O, which are easy to confuse.
	recoveryAlphabet  = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
	recoveryCodeCount = 10
	recoveryCodeLen   = 10
)

// NewRecoveryCodes returns a fresh set of one-time recovery codes, shown as
// XXXXX-XXXXX.
func NewRecoveryCodes() []string {
	codes := make([]string, recoveryCodeCount)
	for i := range codes {
		c := randRecoveryChars(recoveryCodeLen)
		codes[i] = c[:recoveryCodeLen/2] + "-" + c[recoveryCodeLen/2:]
	}
	return codes
}

func randRecoveryChars(n int) string {
	var sb strings.Builder
	size := byte(len(recoveryAlphabet))
	// Rejection sampling keeps the distribution uniform.
	limit := 256 - 256%int(size)
	for sb.Len() < n {
		if b := randBytes(1)[0]; int(b) < limit {
			sb.WriteByte(recoveryAlphabet[b%size])
		}
	}
	return sb.String()
}

// NormalizeRecoveryCode turns typed input into the form that is stored:
// uppercase, without spaces and dashes. ok is false when the result cannot be a
// recovery code.
func NormalizeRecoveryCode(s string) (string, bool) {
	s = strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(s))
	if len(s) != recoveryCodeLen || strings.Trim(s, recoveryAlphabet) != "" {
		return "", false
	}
	return s, true
}
