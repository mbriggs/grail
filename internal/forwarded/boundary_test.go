package forwarded

import (
	"net/http"
	"net/netip"
	"testing"
)

func FuzzForwardedMetadata(f *testing.F) {
	f.Fuzz(func(t *testing.T, s string) {
		ip, err := netip.ParseAddr(s)
		if err != nil {
			return
		}
		r := new(http.Request)
		if IP(With(r, ip, true)) != ip || IP(r).IsValid() {
			t.Fatal(ip)
		}
	})
}
