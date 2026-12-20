package mailbox

import (
	"net/mail"
	"testing"
)

func TestSuppressListAndAutoReplies(t *testing.T) {
	for _, tc := range []struct {
		key, value string
		want       bool
	}{
		{"List-Id", "<news.example>", true}, {"Precedence", "BuLK", true}, {"Precedence", "list", true}, {"Precedence", "junk", true}, {"Precedence", "normal", false}, {"X-Auto-Response-Suppress", "DR, AutoReply", true}, {"X-Auto-Response-Suppress", "All", true}, {"X-Auto-Response-Suppress", "OOF", true}, {"X-Auto-Response-Suppress", "DR", false},
	} {
		if got := suppressReply(mail.Header{tc.key: {tc.value}}); got != tc.want {
			t.Errorf("%s: %s: got %v", tc.key, tc.value, got)
		}
	}
}
