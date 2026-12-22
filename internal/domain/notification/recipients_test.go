package notification

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/audit"
	"github.com/askuksov/yalkos/internal/domain/event"
)

func TestIDOf(t *testing.T) {
	id := uuid.New()
	var none *uuid.UUID
	cases := []struct {
		name string
		v    any
		ok   bool
	}{
		{"uuid", id, true},
		{"pointer", &id, true},
		{"string", id.String(), true},
		{"nil", nil, false},
		{"nil pointer", none, false},
		{"empty string", "", false},
		{"not an id", "x", false},
		{"nil uuid", uuid.Nil, false},
	}
	for _, tc := range cases {
		got, ok := idOf(tc.v)
		if ok != tc.ok || (ok && got != id) {
			t.Errorf("%s: idOf = %v, %v", tc.name, got, ok)
		}
	}
}

func TestExcerpt(t *testing.T) {
	md := "## Plan\n\nSee **this** and [the doc](https://x.test) for `code`,\n> [@Ann](mention:" + uuid.NewString() + ") agreed.\n\n```go\nx := 1\n```\n- one\n- two"
	if got, want := excerpt(md), "Plan See this and the doc for code, @Ann agreed. x := 1 one two"; got != want {
		t.Errorf("excerpt = %q, want %q", got, want)
	}
	long := strings.Repeat("é", 250)
	if got := excerpt(long); got != strings.Repeat("é", 200) {
		t.Errorf("long excerpt has %d characters, want 200", len([]rune(got)))
	}
}

func TestIssueUpdatedRules(t *testing.T) {
	a, b, s1, s2 := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	mention := func(id uuid.UUID) string { return "[@x](mention:" + id.String() + ")" }
	r := issueUpdated(map[string]audit.Change{
		"assigneeId":  {From: &a, To: b.String()},
		"stateId":     {From: s1, To: s2.String()},
		"description": {From: mention(a), To: mention(a) + " " + mention(b)},
	}, "")
	want := []candidate{{b, KindAssigned}, {a, KindUnassigned}, {b, KindMentioned}}
	if !slices.Equal(r.direct, want) {
		t.Errorf("direct = %v, want %v", r.direct, want)
	}
	// The first reason wins when the rows are written.
	if !slices.Equal(r.subscribe, []subscription{{b, reasonAssignee}, {b, reasonMention}}) {
		t.Errorf("subscribe = %v", r.subscribe)
	}
	if r.followers != KindState || r.stateFrom != s1 || r.stateTo != s2 {
		t.Errorf("followers = %q %v→%v", r.followers, r.stateFrom, r.stateTo)
	}
	moved := issueUpdated(map[string]audit.Change{"stateId": {From: s1, To: s2}, "projectId": {From: a, To: b}}, "")
	deleted := issueUpdated(map[string]audit.Change{"stateId": {From: s1, To: s2}}, event.CauseStateDeleted)
	if moved.followers != "" || deleted.followers != "" {
		t.Errorf("state change notified on a move (%q) or a state deletion (%q)", moved.followers, deleted.followers)
	}
}

func TestChooseStrongestLeft(t *testing.T) {
	actor, b, c, d, gone := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	r := rules{
		direct:    []candidate{{b, KindAssigned}, {b, KindMentioned}, {c, KindMentioned}, {actor, KindMentioned}, {gone, KindAssigned}},
		followers: KindComment,
	}
	got := choose(r, audience{
		actor:     actor,
		followers: []uuid.UUID{actor, b, c, d, gone},
		active:    map[uuid.UUID]bool{actor: true, b: true, c: true, d: true},
		canSee:    func(uuid.UUID) bool { return true },
		// b muted mentions, d muted comments.
		wants: func(u uuid.UUID, cat Category) bool {
			return (u != b || cat != CategoryMentions) && (u != d || cat != CategoryComments)
		},
	})
	want := []candidate{{b, KindAssigned}, {c, KindMentioned}}
	if !slices.Equal(got, want) {
		t.Errorf("choose = %v, want %v", got, want)
	}
}
