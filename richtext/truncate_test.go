package richtext_test

import (
	"strings"
	"testing"

	"github.com/mbriggs/grail/richtext"
)

func TestTruncate(t *testing.T) {
	for _, tc := range []struct {
		text         string
		marker, want string
		limit        int
	}{
		{text: "unchanged", limit: 9, marker: "...", want: "unchanged"},
		{text: "茶🍵", limit: 2, marker: "…", want: "茶🍵"},
		{text: "茶🍵🥄", limit: 2, marker: "…", want: "茶…"},
		{text: "Hello World!", limit: 10, marker: "[...]", want: "Hello[...]"},
		{text: "Hello", limit: 2, marker: "茶🍵🥄", want: "茶🍵"},
		{text: "Hello", limit: 0, marker: "...", want: ""},
		{text: "Hello", limit: -1, marker: "...", want: ""},
		{text: "A\u0301B", limit: 1, marker: "", want: "A"},
		{text: strings.Repeat("茶", 100000), limit: 3, marker: "…", want: "茶茶…"},
	} {
		if got := richtext.Truncate(tc.text, tc.limit, tc.marker); got != tc.want {
			t.Errorf("limit %d, marker %q got %q want %q", tc.limit, tc.marker, got, tc.want)
		}
	}
}
