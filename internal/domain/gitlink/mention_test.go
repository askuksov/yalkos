package gitlink_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/gitlink"
)

func TestFind(t *testing.T) {
	const base = "http://y.test"
	id := uuid.MustParse("01938f3e-0000-7000-8000-000000000001")
	issue := func(key string, n int, src gitlink.Source) gitlink.Mention {
		return gitlink.Mention{Kind: gitlink.MentionIssue, Key: key, Number: n, Source: src}
	}
	finder := gitlink.NewFinder(base)
	cases := []struct {
		name, text string
		src        gitlink.Source
		want       []gitlink.Mention
	}{
		{"two keys", "Fix YAL-6 and YAL-61", gitlink.SourceCommit, []gitlink.Mention{issue("YAL", 6, gitlink.SourceCommit), issue("YAL", 61, gitlink.SourceCommit)}},
		{"longer key", "AYAL-6", gitlink.SourceCommit, []gitlink.Mention{issue("AYAL", 6, gitlink.SourceCommit)}},
		{"glued to lower case", "xYAL-6", gitlink.SourceCommit, nil},
		{"glued suffix", "YAL-6x", gitlink.SourceCommit, nil},
		{"lower case in text", "api-2 call", gitlink.SourceCommit, nil},
		{"lower case in PR title", "fix yal-6", gitlink.SourcePRTitle, nil},
		{"branch", "yal-6-git-links", gitlink.SourceBranch, []gitlink.Mention{issue("YAL", 6, gitlink.SourceBranch)}},
		{"PR head branch", "feature/yal-6", gitlink.SourcePRBranch, []gitlink.Mention{issue("YAL", 6, gitlink.SourcePRBranch)}},
		{"zero number", "YAL-0", gitlink.SourceCommit, nil},
		{"leading zero", "YAL-06", gitlink.SourceCommit, nil},
		{"digits first in key", "1AB-2", gitlink.SourceCommit, nil},
		{"key too long", "ABCDEFGH-1", gitlink.SourceCommit, nil},
		{"in brackets", "[ENG-12] (ENG-13).", gitlink.SourcePRBody, []gitlink.Mention{issue("ENG", 12, gitlink.SourcePRBody), issue("ENG", 13, gitlink.SourcePRBody)}},
		{"duplicate", "YAL-6 YAL-6", gitlink.SourceCommit, []gitlink.Mention{issue("YAL", 6, gitlink.SourceCommit)}},
		{"comment URL", "See " + base + "/issue/YAL-6#comment-" + id.String() + " please", gitlink.SourcePRBody,
			[]gitlink.Mention{{Kind: gitlink.MentionComment, Key: "YAL", Number: 6, ID: id, Source: gitlink.SourcePRBody}}},
		{"issue URL", base + "/issue/YAL-7", gitlink.SourceCommit, []gitlink.Mention{issue("YAL", 7, gitlink.SourceCommit)}},
		{"milestone URL", "for " + base + "/p/YAL/milestones/" + id.String(), gitlink.SourcePRBody,
			[]gitlink.Mention{{Kind: gitlink.MentionMilestone, Key: "YAL", ID: id, Source: gitlink.SourcePRBody}}},
		{"URL of another host", "http://other.test/issue/YAL-6", gitlink.SourceCommit, []gitlink.Mention{issue("YAL", 6, gitlink.SourceCommit)}},
		{"comment URL and key", "YAL-5 " + base + "/issue/YAL-6#comment-" + id.String(), gitlink.SourcePRBody,
			[]gitlink.Mention{issue("YAL", 5, gitlink.SourcePRBody), {Kind: gitlink.MentionComment, Key: "YAL", Number: 6, ID: id, Source: gitlink.SourcePRBody}}},
		{"bad comment id", base + "/issue/YAL-6#comment-nope", gitlink.SourcePRBody, []gitlink.Mention{issue("YAL", 6, gitlink.SourcePRBody)}},
		{"base prefix of a longer host", "http://y.test.evil/issue/YAL-6#comment-" + id.String(), gitlink.SourcePRBody, []gitlink.Mention{issue("YAL", 6, gitlink.SourcePRBody)}},
	}
	for _, c := range cases {
		got := finder.Find(c.text, c.src)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: Find(%q) = %+v, want %+v", c.name, c.text, got, c.want)
		}
	}
}

func TestFinderCapsMentions(t *testing.T) {
	f := gitlink.NewFinder("http://y.test")
	var keys []string
	for i := 1; i <= 150; i++ {
		keys = append(keys, fmt.Sprintf("YAL-%d", i))
	}
	got := f.Find(strings.Join(keys, " "), gitlink.SourceCommit)
	if len(got) != 100 {
		t.Fatalf("got %d mentions, want 100", len(got))
	}
	for i, m := range got {
		if m.Number != i+1 {
			t.Fatalf("mention %d is YAL-%d, want the first ones in text order", i, m.Number)
		}
	}
	// Repeats do not count against the cap.
	dup := strings.Repeat("YAL-1 ", 300) + strings.Join(keys[1:], " ")
	if n := len(f.Find(dup, gitlink.SourceCommit)); n != 100 {
		t.Fatalf("with repeats got %d mentions, want 100", n)
	}
}

func TestFinderCapsMentionsWithURLs(t *testing.T) {
	const base = "http://y.test"
	f := gitlink.NewFinder(base)
	var parts []string
	for i := 1; i <= 99; i++ {
		parts = append(parts, fmt.Sprintf("YAL-%d", i))
	}
	for i := 1; i <= 3; i++ {
		parts = append(parts, fmt.Sprintf("%s/issue/ENG-%d", base, i))
	}
	got := f.Find(strings.Join(parts, " "), gitlink.SourcePRBody)
	if len(got) != 100 {
		t.Fatalf("got %d mentions, want 100", len(got))
	}
	for i, m := range got[:99] {
		if m.Key != "YAL" || m.Number != i+1 {
			t.Fatalf("mention %d is %s-%d, want YAL-%d", i, m.Key, m.Number, i+1)
		}
	}
	if last := got[99]; last.Kind != gitlink.MentionIssue || last.Key != "ENG" || last.Number != 1 {
		t.Fatalf("last mention = %+v, want the first URL (ENG-1)", last)
	}
}

func TestFinderCapsInterleaved(t *testing.T) {
	const base = "http://y.test"
	f := gitlink.NewFinder(base)
	var parts, want []string
	for i := 1; i <= 80; i++ {
		parts = append(parts, fmt.Sprintf("YAL-%d", i), fmt.Sprintf("%s/issue/ENG-%d", base, i))
		want = append(want, fmt.Sprintf("YAL-%d", i), fmt.Sprintf("ENG-%d", i))
	}
	got := f.Find(strings.Join(parts, " "), gitlink.SourcePRBody)
	if len(got) != 100 {
		t.Fatalf("got %d mentions, want 100", len(got))
	}
	for i, m := range got {
		if id := fmt.Sprintf("%s-%d", m.Key, m.Number); id != want[i] {
			t.Fatalf("mention %d is %s, want %s: order of appearance lost", i, id, want[i])
		}
	}
}

func TestFinderCapsURLsOnly(t *testing.T) {
	const base = "http://y.test"
	f := gitlink.NewFinder(base)
	var parts []string
	for i := 1; i <= 150; i++ {
		parts = append(parts, fmt.Sprintf("%s/issue/ENG-%d", base, i))
	}
	got := f.Find(strings.Join(parts, " "), gitlink.SourcePRBody)
	if len(got) != 100 {
		t.Fatalf("got %d mentions, want 100", len(got))
	}
	for i, m := range got {
		if m.Kind != gitlink.MentionIssue || m.Key != "ENG" || m.Number != i+1 {
			t.Fatalf("mention %d = %+v, want ENG-%d: the first URLs in text order", i, m, i+1)
		}
	}
}

func TestFinderCompilesOnce(t *testing.T) {
	const text = "Fix YAL-6"
	f := gitlink.NewFinder("http://y.test")
	reused := testing.AllocsPerRun(50, func() { f.Find(text, gitlink.SourceCommit) })
	fresh := testing.AllocsPerRun(50, func() { gitlink.NewFinder("http://y.test").Find(text, gitlink.SourceCommit) })
	// Building a Finder compiles the URL expression, which takes dozens of
	// allocations; Find alone must stay far below that.
	if reused*4 >= fresh {
		t.Fatalf("Find allocates %.0f per call, NewFinder+Find %.0f: the expression is compiled per call", reused, fresh)
	}
}
