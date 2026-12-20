package naming

import (
	"testing"
)

func TestAcronymBoundaries(t *testing.T) {
	if got := Snake("HTTP2APIResponse"); got != "http2_api_response" {
		t.Fatal(got)
	}
}
