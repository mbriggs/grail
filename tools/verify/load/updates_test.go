package load

import (
	"strings"
	"testing"
	"time"
)

// An update counts only if the browser would show it on the page that waits for it.
func TestReceive(t *testing.T) {
	const right = `{"identifier":"mine","message":"<turbo-stream action=\"update\" target=\"price\"><template><span data-price=\"7\">7</span></template></turbo-stream>"}`
	for name, c := range map[string]struct{ sent, failure string }{
		"right":                {right, ""},
		"ping":                 {`{"type":"ping","message":1798777912}`, "left"},
		"another subscription": {strings.Replace(right, "mine", "other", 1), "an update for another subscription"},
		"another target":       {strings.Replace(right, `target=\"price`, `target=\"prices`, 1), "an update that the page can't show"},
		"another action":       {strings.Replace(right, "update", "append", 1), "an update that the page can't show"},
		"another price":        {strings.Replace(right, `price=\"7`, `price=\"8`, 1), "a page got an update twice, or one that wasn't for it"},
	} {
		l := &Updates{}
		l.Expect("price 7", time.Now(), true, 3)
		l.Receive(3, "mine", []byte(c.sent), nil)
		var out strings.Builder
		if _, err := l.Report(&out); err != nil {
			t.Fatal(err)
		}
		left := l.Left() == 1
		switch c.failure {
		case "":
			if left || strings.Contains(out.String(), "times:") {
				t.Errorf("%s: %v\n%s", name, left, &out)
			}
		case "left":
			if !left || strings.Contains(out.String(), "times:") {
				t.Errorf("%s: %v\n%s", name, left, &out)
			}
		default:
			if !strings.Contains(out.String(), "1 times: "+c.failure) {
				t.Errorf("%s:\n%s", name, &out)
			}
		}
	}
}
