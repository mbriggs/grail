package localpath

import (
	"net/url"
	"testing"
)

func FuzzLocalLink(f *testing.F) {
	f.Fuzz(func(t *testing.T, s string) {
		if !Valid(s) {
			return
		}
		u, err := url.Parse(s)
		if err != nil || u.IsAbs() || u.Host != "" {
			t.Fatal(u, err)
		}
	})
}
