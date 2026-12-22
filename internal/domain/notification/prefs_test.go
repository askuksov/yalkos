package notification_test

import (
	"testing"

	"github.com/askuksov/yalkos/internal/domain/notification"
)

const channel = notification.Target("0193f6a0-0000-7000-8000-000000000001")

func TestDefaults(t *testing.T) {
	cases := []struct {
		c                     notification.Category
		inbox, email, channel bool
	}{
		{notification.CategoryAssignments, true, true, true},
		{notification.CategoryMentions, true, true, true},
		{notification.CategoryComments, true, false, false},
		{notification.CategoryStates, true, false, false},
		{notification.CategoryDueDates, true, true, true},
	}
	for _, tc := range cases {
		if got := notification.Default(tc.c, notification.TargetInbox); got != tc.inbox {
			t.Errorf("Default(%s, inbox) = %v, want %v", tc.c, got, tc.inbox)
		}
		if got := notification.Default(tc.c, notification.TargetEmail); got != tc.email {
			t.Errorf("Default(%s, email) = %v, want %v", tc.c, got, tc.email)
		}
		if got := notification.Default(tc.c, channel); got != tc.channel {
			t.Errorf("Default(%s, channel) = %v, want %v", tc.c, got, tc.channel)
		}
	}
	kinds := map[notification.Kind]notification.Category{
		notification.KindAssigned: notification.CategoryAssignments, notification.KindUnassigned: notification.CategoryAssignments,
		notification.KindMentioned: notification.CategoryMentions, notification.KindComment: notification.CategoryComments,
		notification.KindState:   notification.CategoryStates,
		notification.KindDueSoon: notification.CategoryDueDates, notification.KindOverdue: notification.CategoryDueDates,
	}
	for k, want := range kinds {
		if got := notification.CategoryOf(k); got != want {
			t.Errorf("CategoryOf(%s) = %s, want %s", k, got, want)
		}
	}
}

func TestPrefsOverride(t *testing.T) {
	p := notification.NewPrefs([]notification.Pref{
		{Category: notification.CategoryComments, Target: notification.TargetEmail, Enabled: true},
		{Category: notification.CategoryMentions, Target: channel, Enabled: false},
	})
	if !p.Enabled(notification.CategoryComments, notification.TargetEmail) {
		t.Error("comments by email: stored on, got off")
	}
	if p.Enabled(notification.CategoryMentions, channel) {
		t.Error("mentions on the channel: stored off, got on")
	}
	// Everything not stored keeps its default.
	if !p.Enabled(notification.CategoryMentions, notification.TargetEmail) || p.Enabled(notification.CategoryComments, channel) {
		t.Error("defaults lost next to stored overrides")
	}
	if !(notification.Prefs{}).Enabled(notification.CategoryStates, notification.TargetInbox) {
		t.Error("zero Prefs: states in the inbox must be on")
	}
}
