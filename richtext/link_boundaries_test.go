package richtext

import (
	"strings"
	"testing"
)

func TestAutoLinkMalformedAnchorAndUnicodeSpace(t *testing.T) {
	p := LinkPolicy{}
	got := p.AutoLink(`</a><a href="https://example.org">www.example.org</a> www.youtube.com/@handle&nbsp;tail`)
	if strings.Count(string(got), "<a ") != 2 || !strings.Contains(string(got), `href="http://www.youtube.com/@handle"`) || strings.Contains(string(got), "handle\u00a0tail</a>") {
		t.Fatal(got)
	}
}
