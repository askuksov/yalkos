package email

import "time"

// RedactAddresses exposes redactAddresses to the tests.
var RedactAddresses = redactAddresses

// IsLocalHost exposes isLocalHost to the tests.
var IsLocalHost = isLocalHost

// SetTestTimeout shortens the bound of a test email.
func SetTestTimeout(s *Service, d time.Duration) { s.testTimeout = d }

// TestSendTimeout exposes testSendTimeout to the tests.
const TestSendTimeout = testSendTimeout
