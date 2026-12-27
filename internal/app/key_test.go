package app

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/askuksov/yalkos/internal/domain/account"
)

func TestKeyErrorText(t *testing.T) {
	for _, cause := range []error{account.ErrKeyMissing, account.ErrKeyMismatch} {
		err := keyError(fmt.Errorf("startup: %w", cause))
		if !errors.Is(err, cause) {
			t.Errorf("%v: cause is lost: %v", cause, err)
		}
		for _, s := range []string{"SECRET_KEY_FILE", "put the right key back", "yalkos user reset-2fa --all"} {
			if !strings.Contains(err.Error(), s) {
				t.Errorf("%v: %q lacks %q", cause, err, s)
			}
		}
	}
	other := errors.New("database is down")
	if err := keyError(other); err != other {
		t.Errorf("keyError(other) = %v, want it unchanged", err)
	}
}
