package gitlink

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// Source is where a mention was found.
type Source string

// Mention sources.
const (
	SourceBranch   Source = "branch"
	SourceCommit   Source = "commit"
	SourcePRTitle  Source = "pr_title"
	SourcePRBody   Source = "pr_body"
	SourcePRBranch Source = "pr_branch"
)

// MentionKind is what a mention points to.
type MentionKind int

// Mention kinds.
const (
	MentionIssue MentionKind = iota + 1
	MentionMilestone
	MentionComment
)

// Mention is an issue key or a Yalkos URL found in text. Issue: Key and
// Number. Comment: the issue's Key and Number and the comment ID. Milestone:
// the project Key and the milestone ID.
type Mention struct {
	Kind   MentionKind
	Key    string
	Number int
	ID     uuid.UUID
	Source Source
}

const (
	keyPart = `([A-Za-z][A-Za-z0-9]{0,6})`
	numPart = `([1-9][0-9]{0,9})`
	uuidRe  = `([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})`
)

var (
	keyUpperRe = regexp.MustCompile(`[A-Z][A-Z0-9]{0,6}-` + numPart)
	keyAnyRe   = regexp.MustCompile(keyPart + `-` + numPart)
)

// urlRe matches Yalkos URLs under base: an issue, a comment of an issue or a
// milestone of a project.
func urlRe(base string) *regexp.Regexp {
	return regexp.MustCompile(regexp.QuoteMeta(base) +
		`/(?:issue/` + keyPart + `-` + numPart + `(?:#comment-` + uuidRe + `)?|p/` + keyPart + `/milestones/` + uuidRe + `)`)
}

func isAlnum(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z'
}

// bounded reports that text[start:end] is not glued to letters or digits.
func bounded(text string, start, end int) bool {
	return (start == 0 || !isAlnum(text[start-1])) && (end == len(text) || !isAlnum(text[end]))
}

// FindMentions returns the mentions in text, in order of first appearance,
// without duplicates. URLs under baseURL come first in the scan and are
// consumed, so the key inside a comment URL links the comment only. Keys are
// case-insensitive in branch names, upper case elsewhere.
func FindMentions(text string, src Source, baseURL string) []Mention {
	type found struct {
		at int
		m  Mention
	}
	var all []found
	rest := []byte(text)
	if baseURL = strings.TrimSuffix(baseURL, "/"); baseURL != "" {
		for _, ix := range urlRe(baseURL).FindAllStringSubmatchIndex(text, -1) {
			if ix[1] < len(text) && isAlnum(text[ix[1]]) {
				continue // the URL goes on: not one we know
			}
			g := func(i int) string {
				if ix[2*i] < 0 {
					return ""
				}
				return text[ix[2*i]:ix[2*i+1]]
			}
			var m Mention
			switch {
			case g(1) != "" && g(3) != "":
				id, err := uuid.Parse(g(3))
				if err != nil {
					continue
				}
				n, _ := strconv.Atoi(g(2))
				m = Mention{Kind: MentionComment, Key: strings.ToUpper(g(1)), Number: n, ID: id}
			case g(1) != "":
				n, _ := strconv.Atoi(g(2))
				m = Mention{Kind: MentionIssue, Key: strings.ToUpper(g(1)), Number: n}
			default:
				id, err := uuid.Parse(g(5))
				if err != nil {
					continue
				}
				m = Mention{Kind: MentionMilestone, Key: strings.ToUpper(g(4)), ID: id}
			}
			all = append(all, found{ix[0], m})
			for i := ix[0]; i < ix[1]; i++ {
				rest[i] = ' '
			}
		}
	}
	re := keyUpperRe
	if src == SourceBranch || src == SourcePRBranch {
		re = keyAnyRe
	}
	blanked := string(rest)
	for _, ix := range re.FindAllStringIndex(blanked, -1) {
		if !bounded(blanked, ix[0], ix[1]) {
			continue
		}
		key, num, _ := strings.Cut(blanked[ix[0]:ix[1]], "-")
		n, _ := strconv.Atoi(num)
		all = append(all, found{ix[0], Mention{Kind: MentionIssue, Key: strings.ToUpper(key), Number: n}})
	}
	// Order of appearance; URLs and keys were collected in two passes.
	for i := 1; i < len(all); i++ {
		for j := i; j > 0 && all[j].at < all[j-1].at; j-- {
			all[j], all[j-1] = all[j-1], all[j]
		}
	}
	var out []Mention
	seen := map[Mention]bool{}
	for _, f := range all {
		f.m.Source = src
		if !seen[f.m] {
			seen[f.m] = true
			out = append(out, f.m)
		}
	}
	return out
}
