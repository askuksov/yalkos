package gitlink

import (
	"strings"
	"unicode/utf8"

	"github.com/askuksov/yalkos/internal/domain/kit"
	"github.com/askuksov/yalkos/internal/githost"
)

const (
	maxName        = 100
	maxConnections = 50
)

// validName trims a connection name and checks it is 1–100 characters.
func validName(v string) (string, error) {
	v = strings.TrimSpace(v)
	if strings.ContainsRune(v, 0) {
		return "", kit.Input("name", kit.ReasonInvalidFormat, "contains an invalid character")
	}
	if v == "" {
		return "", kit.Input("name", kit.ReasonRequired, "is required")
	}
	if utf8.RuneCountInString(v) > maxName {
		return "", kit.Input("name", kit.ReasonTooLong, "is too long").With("max", maxName)
	}
	return v, nil
}

// validProvider accepts a provider whose parser is compiled in.
func validProvider(p Provider) error {
	if _, ok := githost.Lookup(string(p)); !ok {
		return kit.Input("provider", kit.ReasonInvalidFormat, "unknown provider")
	}
	return nil
}
