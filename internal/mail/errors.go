package mail

import (
	"errors"
	"fmt"
	"net/textproto"
	"strings"
	"unicode"
)

// maxErrorRunes bounds the error text shown to admins and logged.
const maxErrorRunes = 300

// SafeError returns text fit for the UI and logs: the SMTP reply
// ("535 5.7.8 Authentication failed") or the network error, each with the
// step that failed in front when the sender made it. Control and format
// characters (such as bidirectional overrides) are removed, line breaks and
// tabs become single spaces and the text is bounded to 300 runes. Errors made
// by the sender never contain credentials; a server reply is passed on as the
// server wrote it. A nil error gives "".
func SafeError(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	// net/smtp returns server replies as *textproto.Error, whose text quotes
	// the reply; show it as the server sent it. Lines of a multi-line reply
	// are joined with "\n", which becomes a space below.
	var reply *textproto.Error
	if errors.As(err, &reply) {
		s = strings.Replace(s, reply.Error(), fmt.Sprintf("%03d %s", reply.Code, reply.Msg), 1)
	}
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, "\uFFFD"))
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxErrorRunes {
		s = string(r[:maxErrorRunes])
	}
	return s
}
