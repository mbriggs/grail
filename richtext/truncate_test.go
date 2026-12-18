package richtext_test

import (
	"strings"
	"testing"

	"github.com/mbriggs/grail/richtext"
)

func TestTruncate(t *testing.T) {
	for _, tc := range []struct {
		text         string
		limit        int
		marker, want string
	}{
		{"unchanged", 9, "...", "unchanged"},
		{"茶🍵", 2, "…", "茶🍵"},
		{"茶🍵🥄", 2, "…", "茶…"},
		{"Hello World!", 10, "[...]", "Hello[...]"},
		{"Hello", 2, "茶🍵🥄", "茶🍵"},
		{"Hello", 0, "...", ""},
		{"Hello", -1, "...", ""},
		{"A\u0301B", 1, "", "A"},
		{strings.Repeat("茶", 100000), 3, "…", "茶茶…"},
	} {
		if got := richtext.Truncate(tc.text, tc.limit, tc.marker); got != tc.want {
			t.Errorf("limit %d, marker %q got %q want %q", tc.limit, tc.marker, got, tc.want)
		}
	}
}
