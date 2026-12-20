package forwarded

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestMetadataScope(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), "GET", "https://example.org", nil)
	ip := netip.MustParseAddr("192.0.2.1")
	proxy := With(r, ip, false)
	if IP(proxy) != ip || IsHTTPS(proxy) || !IsHTTPS(r) || IP(r).IsValid() {
		t.Fatal("proxy metadata escaped its scope")
	}
}
