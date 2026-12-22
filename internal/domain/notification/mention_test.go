package notification_test

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/askuksov/yalkos/internal/domain/notification"
)

var (
	idA = uuid.MustParse("0198a1b2-0000-7000-8000-00000000000a")
	idB = uuid.MustParse("0198a1b2-0000-7000-8000-00000000000b")
)

func TestMentionsInOrderDeduplicated(t *testing.T) {
	md := "hi [A](mention:" + idA.String() + ") and [B](mention:" + idB.String() + ") and [A again](mention:" + idA.String() + ")"
	got := notification.Mentions(md)
	if want := []uuid.UUID{idA, idB}; !slices.Equal(got, want) {
		t.Fatalf("Mentions = %v, want %v", got, want)
	}
}

func TestMentionsIgnoreCode(t *testing.T) {
	a := "[A](mention:" + idA.String() + ")"
	for name, md := range map[string]string{
		"inline":          "`x " + a + "`",
		"double backtick": "``x ` " + a + "``",
		"fence":           "text\n```\n" + a + "\n```\nend",
		"tilde fence":     "~~~go\n" + a + "\n~~~",
		"long fence":      "````\n```\n" + a + "\n```\n````",
		"unclosed fence":  "```\n" + a,
		"indented":        "para\n\n    " + a + "\n",
		"tab indented":    "para\n\n\t" + a + "\n",
	} {
		if got := notification.Mentions(md); len(got) != 0 {
			t.Errorf("%s: Mentions = %v, want none", name, got)
		}
	}
}

func TestMentionsOutsideCodeStillCount(t *testing.T) {
	a, b := "[A](mention:"+idA.String()+")", "[B](mention:"+idB.String()+")"
	for name, md := range map[string]string{
		"after inline code":  "`code` " + b,
		"after fence":        "```\n" + a + "\n```\n" + b,
		"list continuation":  "- item\n  " + b,
		"inner fence line":   "````\n```\n````\n" + b,
		"nested bullet":      "- a\n    - " + b,
		"numbered continue":  "10. item\n    " + b,
		"after paragraph":    "para\n    " + b,
		"list then blank":    "- a\n\n    " + b,
		"code after list":    "- a\n\ntext\n\n    " + a + "\n" + b,
		"after closed fence": "```\nx\n```\n    " + a + "\n\n" + b,
	} {
		got := notification.Mentions(md)
		if !slices.Equal(got, []uuid.UUID{idB}) {
			t.Errorf("%s: Mentions = %v, want [%v]", name, got, idB)
		}
	}
}

func TestMentionsIgnoreMalformed(t *testing.T) {
	for _, md := range []string{
		"[A](mention:not-a-uuid)",
		"[A](mention:" + idA.String()[1:] + ")",
		"[A](mention:" + idA.String() + "0)",
		"[A](https://example.com/" + idA.String() + ")",
		"[A](mention:)",
		"",
	} {
		if got := notification.Mentions(md); len(got) != 0 {
			t.Errorf("Mentions(%q) = %v, want none", md, got)
		}
	}
}
