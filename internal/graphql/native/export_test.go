package native

import (
	"maps"
	"slices"
	"testing"
	"time"
)

// SetLoaderWait sets the loader batch window until t ends.
func SetLoaderWait(t testing.TB, d time.Duration) {
	old := loaderWait
	loaderWait = d
	t.Cleanup(func() { loaderWait = old })
}

// SetAfterInboxPage makes the inbox call f between reading a page and loading
// its issues, until t ends.
func SetAfterInboxPage(t testing.TB, f func()) {
	afterInboxPage = f
	t.Cleanup(func() { afterInboxPage = nil })
}

// GatedAllowed lists the root fields open to a session that has to set up
// two-factor authentication.
func GatedAllowed() []string { return slices.Sorted(maps.Keys(gatedAllowed)) }
