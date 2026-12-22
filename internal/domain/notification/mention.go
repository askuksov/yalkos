// Package notification holds the rules behind issue subscriptions and
// notifications that do not depend on the database.
package notification

import (
	"regexp"
	"strings"

	"github.com/google/uuid"
)

// mentionLink matches the link the editor writes for a mention:
// [Name](mention:<user id>).
var mentionLink = regexp.MustCompile(`\]\(mention:([0-9a-fA-F-]{36})\)`)

// Mentions returns the user ids mentioned in markdown, in order of first
// appearance and without repeats. Links inside code spans, fenced code and
// indented code blocks do not count, and neither do ids that are not UUIDs.
func Mentions(markdown string) []uuid.UUID {
	var out []uuid.UUID
	seen := map[uuid.UUID]bool{}
	var fence fenceState
	for _, line := range strings.Split(markdown, "\n") {
		if fence.skip(line) {
			continue
		}
		for _, m := range mentionLink.FindAllStringSubmatch(stripCodeSpans(line), -1) {
			id, err := uuid.Parse(m[1])
			if err != nil || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// Known limits: code spans that wrap over lines and fences behind a
// blockquote prefix are not tracked.

// listItem matches a line that starts a list item.
var listItem = regexp.MustCompile(`^\s*(?:[-*+]|\d{1,9}[.)])(?:\s|$)`)

// fenceState follows fenced and indented code blocks line by line.
type fenceState struct {
	open  bool
	char  byte
	count int
	// codeOK: the previous line was blank, code, or there was none, so an
	// indented line starts a code block (it cannot interrupt a paragraph).
	started bool
	codeOK  bool
	// inList: the last text line belongs to a list item, where an indented
	// line is a continuation or a nested item, not code.
	inList bool
}

// skip reports whether line is code that mentions must not be read from, and
// moves the state past it.
func (f *fenceState) skip(line string) bool {
	if !f.started {
		f.started, f.codeOK = true, true
	}
	if f.open {
		if char, n, rest := fenceOf(line); n >= f.count && char == f.char && strings.TrimSpace(rest) == "" {
			f.open = false
		}
		return true
	}
	if char, n, _ := fenceOf(line); n >= 3 {
		f.open, f.char, f.count, f.codeOK = true, char, n, true
		return true
	}
	if strings.TrimSpace(line) == "" {
		f.codeOK = true
		return false
	}
	indented := strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t")
	if indented && f.codeOK && !f.inList {
		return true
	}
	switch {
	case listItem.MatchString(line):
		f.inList = true
	case !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t"):
		f.inList = false
	}
	f.codeOK = false
	return false
}

// fenceOf returns the fence character and length a line opens or closes with
// (up to three spaces of indent, then at least three backticks or tildes),
// and what follows the run. n is 0 when the line is no fence.
func fenceOf(line string) (char byte, n int, rest string) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 || trimmed == "" || (trimmed[0] != '`' && trimmed[0] != '~') {
		return 0, 0, ""
	}
	char = trimmed[0]
	for n < len(trimmed) && trimmed[n] == char {
		n++
	}
	rest = trimmed[n:]
	if char == '`' && strings.Contains(rest, "`") {
		// A backtick run with more backticks after it is an inline span.
		return 0, 0, ""
	}
	return char, n, rest
}

// stripCodeSpans removes inline code spans: a run of backticks up to the next
// run of the same length. An unmatched run is kept as plain text.
func stripCodeSpans(line string) string {
	if !strings.Contains(line, "`") {
		return line
	}
	var b strings.Builder
	for i := 0; i < len(line); {
		if line[i] != '`' {
			b.WriteByte(line[i])
			i++
			continue
		}
		n := runLen(line, i)
		if end := closingRun(line, i+n, n); end >= 0 {
			i = end + n
			continue
		}
		b.WriteString(line[i : i+n])
		i += n
	}
	return b.String()
}

func runLen(s string, i int) int {
	n := 0
	for i+n < len(s) && s[i+n] == '`' {
		n++
	}
	return n
}

// closingRun returns where the next run of exactly n backticks starts at or
// after from, or -1.
func closingRun(s string, from, n int) int {
	for i := from; i < len(s); {
		if s[i] != '`' {
			i++
			continue
		}
		m := runLen(s, i)
		if m == n {
			return i
		}
		i += m
	}
	return -1
}
