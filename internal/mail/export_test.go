package mail

import "testing"

// StubIDs makes Bytes use a fixed MIME boundary and Message-ID local part
// until the test ends.
func StubIDs(t testing.TB, boundary, id string) {
	t.Helper()
	oldBoundary, oldID := newBoundary, newMessageID
	newBoundary = func() string { return boundary }
	newMessageID = func() string { return id }
	t.Cleanup(func() { newBoundary, newMessageID = oldBoundary, oldID })
}

// CodeKeys lists the catalog keys that Go code, not a template, selects.
var CodeKeys = codeKeys
