package paths

import (
	"testing"
)

func TestInvitationEscaping(t *testing.T) {
	if got := VerifiedJoin("a/b", "a+b &c"); got != "/join/a%2Fb?verification_token=a%2Bb+%26c" {
		t.Fatal(got)
	}
}
