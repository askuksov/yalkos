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

// maxMentions caps the distinct mentions taken from one text; the first ones
// in text order win.
const maxMentions = 100

// Finder finds mentions in text. It holds the URL expression of one base URL,
// compiled once; it is safe for concurrent use.
type Finder struct {
	urls *regexp.Regexp // nil without a base URL
}

// NewFinder builds a finder of Yalkos URLs under baseURL (none when empty) and
// issue keys.
func NewFinder(baseURL string) *Finder {
	f := &Finder{}
	if baseURL = strings.TrimSuffix(baseURL, "/"); baseURL != "" {
		// An issue, a comment of an issue or a milestone of a project.
		f.urls = regexp.MustCompile(regexp.QuoteMeta(baseURL) +
			`/(?:issue/` + keyPart + `-` + numPart + `(?:#comment-` + uuidRe + `)?|p/` + keyPart + `/milestones/` + uuidRe + `)`)
	}
	return f
}

func isAlnum(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z'
}

// bounded reports that text[start:end] is not glued to letters or digits.
func bounded(text string, start, end int) bool {
	return (start == 0 || !isAlnum(text[start-1])) && (end == len(text) || !isAlnum(text[end]))
}

// hit is a mention and where in the text it starts.
type hit struct {
	at int
	m  Mention
}

// Find returns the mentions in text, in order of first appearance, without
// duplicates, at most maxMentions. URLs under the base URL come first in the
// scan and are consumed, so the key inside a comment URL links the comment
// only. Keys are case-insensitive in branch names, upper case elsewhere.
func (f *Finder) Find(text string, src Source) []Mention {
	urls, blanked := f.findURLs(text)
	re := keyUpperRe
	if src == SourceBranch || src == SourcePRBranch {
		re = keyAnyRe
	}
	// Keys are scanned one by one and merged with the URLs, both in text
	// order, so the scan stops with the cap instead of listing every match.
	off := 0
	nextKey := func() (hit, bool) {
		for off < len(blanked) {
			ix := re.FindStringIndex(blanked[off:])
			if ix == nil {
				break
			}
			start, end := off+ix[0], off+ix[1]
			off = end
			if !bounded(blanked, start, end) {
				continue
			}
			key, num, _ := strings.Cut(blanked[start:end], "-")
			n, _ := strconv.Atoi(num)
			return hit{start, Mention{Kind: MentionIssue, Key: strings.ToUpper(key), Number: n}}, true
		}
		return hit{}, false
	}
	var out []Mention
	// seen drops repeats across URLs and keys, so the first appearance of a
	// mention in the text decides its place.
	seen := map[Mention]bool{}
	add := func(x hit) {
		x.m.Source = src
		if !seen[x.m] {
			seen[x.m] = true
			out = append(out, x.m)
		}
	}
	k, haveKey := nextKey()
	for len(out) < maxMentions && (len(urls) > 0 || haveKey) {
		if len(urls) > 0 && (!haveKey || urls[0].at < k.at) {
			add(urls[0])
			urls = urls[1:]
			continue
		}
		add(k)
		k, haveKey = nextKey()
	}
	return out
}

// findURLs returns the Yalkos URL mentions of text and the text with the URLs
// blanked out. It stops once the URLs alone make maxMentions distinct
// mentions: nothing after them can be among the first ones.
func (f *Finder) findURLs(text string) ([]hit, string) {
	if f.urls == nil {
		return nil, text
	}
	var all []hit
	rest := []byte(text)
	// distinct counts the URL mentions without repeats, for the early stop;
	// Find does the dedupe itself, as keys can repeat a URL's mention too.
	distinct := map[Mention]bool{}
	for off := 0; off < len(text) && len(distinct) < maxMentions; {
		ix := f.urls.FindStringSubmatchIndex(text[off:])
		if ix == nil {
			break
		}
		for i := range ix {
			if ix[i] >= 0 {
				ix[i] += off
			}
		}
		off = ix[1]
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
		all = append(all, hit{ix[0], m})
		distinct[m] = true
		for i := ix[0]; i < ix[1]; i++ {
			rest[i] = ' '
		}
	}
	return all, string(rest)
}
