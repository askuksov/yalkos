package githost_test

import (
	"testing"

	"github.com/askuksov/yalkos/internal/githost"
)

func TestAuthorName(t *testing.T) {
	for in, want := range map[string]string{
		"Ann <ann@x.io>":           "Ann",
		"ann@x.io <ann@x.io>":      "",
		"ann@x.io":                 "",
		"  Ann  ":                  "Ann",
		"":                         "",
		"  Ann Lee   <ann@x.io>  ": "Ann Lee",
		"<ann@x.io>":               "",
		"Ann Lee":                  "Ann Lee",
	} {
		if got := githost.AuthorName(in); got != want {
			t.Errorf("AuthorName(%q) = %q, want %q", in, got, want)
		}
	}
}
