package notification

import (
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/audit"
	"github.com/askuksov/yalkos/internal/domain/event"
)

// Why someone follows an issue.
const (
	reasonCreator  = "creator"
	reasonAssignee = "assignee"
	reasonMention  = "mention"
	reasonComment  = "comment"
)

// subscription asks to subscribe user to the issue for reason.
type subscription struct {
	user   uuid.UUID
	reason string
}

// candidate is a person a change may notify, with the kind of notification.
type candidate struct {
	user uuid.UUID
	kind Kind
}

// rules is what one change asks for before the recipients' filters.
type rules struct {
	subscribe []subscription
	// direct goes to the people named whether they follow the issue or not.
	direct []candidate
	// followers, when set, is the kind every follower gets.
	followers Kind
	// stateFrom and stateTo are the states of a state change.
	stateFrom, stateTo uuid.UUID
}

func (r rules) empty() bool {
	return len(r.subscribe) == 0 && len(r.direct) == 0 && r.followers == ""
}

// mention subscribes and notifies everyone mentioned.
func (r *rules) mention(ids []uuid.UUID) {
	for _, id := range ids {
		r.subscribe = append(r.subscribe, subscription{id, reasonMention})
		r.direct = append(r.direct, candidate{id, KindMentioned})
	}
}

// issueCreated: the creator, the assignee and the people the description
// mentions follow the new issue; the assignee and the mentioned are notified.
func issueCreated(creator uuid.UUID, assignee *uuid.UUID, description string) rules {
	r := rules{subscribe: []subscription{{creator, reasonCreator}}}
	if assignee != nil {
		r.subscribe = append(r.subscribe, subscription{*assignee, reasonAssignee})
		r.direct = append(r.direct, candidate{*assignee, KindAssigned})
	}
	r.mention(Mentions(description))
	return r
}

// issueUpdated reads an issue's diff: a new assignee follows the issue and is
// notified, as is the previous one; a state change goes to the followers
// unless the issue moved to another project or its state was deleted; people
// newly mentioned in the description follow the issue and are notified.
func issueUpdated(diff map[string]audit.Change, cause event.Cause) rules {
	var r rules
	if ch, ok := diff["assigneeId"]; ok {
		if to, ok := idOf(ch.To); ok {
			r.subscribe = append(r.subscribe, subscription{to, reasonAssignee})
			r.direct = append(r.direct, candidate{to, KindAssigned})
		}
		if from, ok := idOf(ch.From); ok {
			r.direct = append(r.direct, candidate{from, KindUnassigned})
		}
	}
	_, moved := diff["projectId"]
	if ch, ok := diff["stateId"]; ok && !moved && cause != event.CauseStateDeleted {
		from, okFrom := idOf(ch.From)
		to, okTo := idOf(ch.To)
		if okFrom && okTo {
			r.followers, r.stateFrom, r.stateTo = KindState, from, to
		}
	}
	if ch, ok := diff["description"]; ok {
		r.mention(newMentions(ch.From, ch.To))
	}
	return r
}

// commentCreated: the author follows the issue; the people the comment
// mentions follow it and are notified; the other followers get the comment.
func commentCreated(author uuid.UUID, body string) rules {
	r := rules{subscribe: []subscription{{author, reasonComment}}, followers: KindComment}
	r.mention(Mentions(body))
	return r
}

// commentUpdated: only the people an edit newly mentions are notified.
func commentUpdated(diff map[string]audit.Change) rules {
	var r rules
	if ch, ok := diff["body"]; ok {
		r.mention(newMentions(ch.From, ch.To))
	}
	return r
}

// newMentions returns who the markdown to mentions and from does not.
func newMentions(from, to any) []uuid.UUID {
	before, _ := from.(string)
	after, _ := to.(string)
	old := map[uuid.UUID]bool{}
	for _, id := range Mentions(before) {
		old[id] = true
	}
	var out []uuid.UUID
	for _, id := range Mentions(after) {
		if !old[id] {
			out = append(out, id)
		}
	}
	return out
}

// idOf reads an id from a diff value: a UUID, a pointer to one, or its text
// after a JSON round trip. Nil, the nil UUID and anything else is no id.
func idOf(v any) (uuid.UUID, bool) {
	var id uuid.UUID
	switch x := v.(type) {
	case uuid.UUID:
		id = x
	case *uuid.UUID:
		if x != nil {
			id = *x
		}
	case string:
		parsed, err := uuid.Parse(x)
		if err != nil {
			return uuid.Nil, false
		}
		id = parsed
	}
	return id, id != uuid.Nil
}

// audience is what the filters know about the people a change may notify.
type audience struct {
	actor uuid.UUID
	// followers are the people following the issue (not those who unfollowed).
	followers []uuid.UUID
	active    map[uuid.UUID]bool
	canSee    func(user uuid.UUID) bool
	// wants tells whether a person gets a category anywhere at all.
	wants func(user uuid.UUID, c Category) bool
}

// choose applies the filters: never the actor, only active people who may see
// the issue, only kinds the person gets somewhere; of what is left, each
// person gets the strongest kind once, in order of first appearance.
func choose(r rules, a audience) []candidate {
	all := slices.Clone(r.direct)
	if r.followers != "" {
		for _, u := range a.followers {
			all = append(all, candidate{u, r.followers})
		}
	}
	var out []candidate
	at := map[uuid.UUID]int{}
	for _, c := range all {
		if c.user == a.actor || !a.active[c.user] || !a.canSee(c.user) || !a.wants(c.user, CategoryOf(c.kind)) {
			continue
		}
		if i, ok := at[c.user]; ok {
			if strength(c.kind) > strength(out[i].kind) {
				out[i].kind = c.kind
			}
			continue
		}
		at[c.user] = len(out)
		out = append(out, c)
	}
	return out
}

// strength orders the kinds one change can bring a person: a mention beats an
// assignment, which beats a comment, which beats a state change.
func strength(k Kind) int {
	switch k {
	case KindMentioned:
		return 4
	case KindAssigned, KindUnassigned:
		return 3
	case KindComment:
		return 2
	case KindState:
		return 1
	}
	return 0
}

// excerptLength is how many characters of a comment a notification keeps.
const excerptLength = 200

var (
	mdLink   = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	mdPrefix = regexp.MustCompile(`^\s*(?:(?:#{1,6}|>|[-*+]|\d{1,9}[.)])\s+)*`)
	mdMarks  = regexp.MustCompile("\\*+|~~|`+")
)

// excerpt turns markdown into plain text on one line, at most excerptLength
// characters: links and images become their text, fence lines, line markers
// (headings, quotes, list items) and emphasis and code marks go away.
func excerpt(markdown string) string {
	var words []string
	for _, line := range strings.Split(markdown, "\n") {
		if _, n, _ := fenceOf(line); n >= 3 {
			continue
		}
		line = mdLink.ReplaceAllString(line, "$1")
		line = mdPrefix.ReplaceAllString(line, "")
		line = mdMarks.ReplaceAllString(line, "")
		words = append(words, strings.Fields(line)...)
	}
	text := []rune(strings.Join(words, " "))
	if len(text) > excerptLength {
		text = text[:excerptLength]
	}
	return strings.TrimSpace(string(text))
}
