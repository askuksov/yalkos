package ratelimit

import (
	"testing"
	"time"
)

func TestAttemptsCountsOnlyCounted(t *testing.T) {
	c := newClock()
	l := NewAttempts(2, 10*time.Minute, c.now)
	// Attempts that do not count leave the budget alone.
	for range 5 {
		if !l.Reserve("a") {
			t.Fatal("uncounted attempts used up the budget")
		}
		l.Finish("a", false)
	}
	for i := range 2 {
		if !l.Reserve("a") {
			t.Fatalf("counted attempt %d refused", i+1)
		}
		l.Finish("a", true)
	}
	if l.Reserve("a") {
		t.Fatal("third counted attempt allowed")
	}
	// Keys are independent.
	if !l.Reserve("b") {
		t.Fatal("another key refused")
	}
}

func TestAttemptsInFlight(t *testing.T) {
	c := newClock()
	l := NewAttempts(2, time.Minute, c.now)
	// Reserved slots count before they finish, so parallel attempts cannot
	// all pass.
	for i := range 2 {
		if !l.Reserve("a") {
			t.Fatalf("reservation %d refused", i+1)
		}
	}
	if l.Reserve("a") {
		t.Fatal("third reservation allowed while two are in flight")
	}
	l.Finish("a", false)
	if !l.Reserve("a") {
		t.Fatal("a released slot is not free again")
	}
	// Finish of an unknown key is ignored.
	l.Finish("unknown", true)
}

func TestAttemptsWindowAndSweep(t *testing.T) {
	c := newClock()
	l := NewAttempts(1, 10*time.Minute, c.now)
	l.Reserve("a")
	l.Finish("a", true)
	c.add(9 * time.Minute)
	if l.Reserve("a") {
		t.Fatal("allowed inside the window")
	}
	c.add(time.Minute)
	if !l.Reserve("a") {
		t.Fatal("refused after the window")
	}
	l.Finish("a", false)
	// An idle key is dropped by the next sweep (at most once a minute).
	c.add(time.Minute)
	l.Reserve("b")
	if len(l.keys) != 1 {
		t.Errorf("%d keys after the sweep, want only b", len(l.keys))
	}
}
