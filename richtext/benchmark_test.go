package richtext

import (
	"strings"
	"testing"
)

func BenchmarkParse(b *testing.B) {
	for _, tc := range []struct{ name, source string }{
		{"Reply", "Look at <a href=\"https://example.org/\">this</a><br>Thanks!"},
		{"Quote", "<blockquote><p>See <b>this</b>?</p></blockquote><div>Yes.</div>"},
		{"List", "<ol>" + strings.Repeat("<li>Plan<ul><li>review</li><li>ship</li></ul></li>", 120) + "</ol>"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(tc.source)))
			for b.Loop() {
				if _, err := Parse(tc.source); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
