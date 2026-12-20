package mailid

import (
	"net/url"
	"strings"
	"testing"
)

func TestContentIDLimit(t *testing.T) {
	local := strings.Repeat("x", 980)
	if !Incoming(local) || Incoming(local+"a") || Incoming(".abc") || Incoming("abc.") || Incoming("a..b") || Incoming("https://example.com") || !Incoming("ii_abc-1.2") {
		t.Fatal("incoming identifier boundary")
	}
	id := strings.Repeat("a", 978) + "@b"
	if !Valid(id) || Valid("a"+id) || Valid("<photo@example.org>") || Valid("a..b@example.org") {
		t.Fatal("content ID wire format or length limit changed")
	}
}

func FuzzContentID(f *testing.F) {
	f.Fuzz(func(t *testing.T, id string) {
		if !Valid(id) {
			return
		}
		u, err := url.Parse("cid:" + id)
		if err != nil || u.Opaque != id || u.String() != "cid:"+id || strings.Count(id, "@") != 1 {
			t.Fatalf("content ID does not round-trip: %q", id)
		}
	})
}
