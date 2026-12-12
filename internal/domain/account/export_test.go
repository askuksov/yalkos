package account

// EmailStatusOf exposes emailStatusOf to the tests.
var EmailStatusOf = emailStatusOf

// SetSyncBackground makes s run its background work inline, so tests see
// its effects as soon as the call returns.
func SetSyncBackground(s *Service) { s.background = func(f func()) { f() } }

// SetAfterPasswordCheck runs f after Login and ChangePassword accept a
// password and before they store anything (nil = nothing).
func SetAfterPasswordCheck(s *Service, f func()) { s.afterPasswordCheck = f }

// FillResetJobs takes every background slot of reset requests until t ends.
func FillResetJobs(t interface{ Cleanup(func()) }, s *Service) {
	n := 0
	for len(s.resetJobs) < cap(s.resetJobs) {
		s.resetJobs <- struct{}{}
		n++
	}
	t.Cleanup(func() {
		for range n {
			<-s.resetJobs
		}
	})
}
