package gitlink_test

import (
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/gitlink"
)

func TestFindMentions(t *testing.T) {
	const base = "http://y.test"
	id := uuid.MustParse("01938f3e-0000-7000-8000-000000000001")
	issue := func(key string, n int, src gitlink.Source) gitlink.Mention {
		return gitlink.Mention{Kind: gitlink.MentionIssue, Key: key, Number: n, Source: src}
	}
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
		got := gitlink.FindMentions(c.text, c.src, base)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: FindMentions(%q) = %+v, want %+v", c.name, c.text, got, c.want)
		}
	}
}
