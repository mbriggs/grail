package localpath

import (
	"testing"
)

func TestPathSegments(t *testing.T) {
	if !Valid("/posts/1?next=../") || Valid("/posts/%2e%2e/home") {
		t.Fatal("path and query segments confused")
	}
}

func TestSearchQuery(t *testing.T) {
	for _, path := range []string{"/search?q=a%09b%01", "/search?q=%ff", "/search?q=%0D%0AX"} {
		if !Valid(path) {
			t.Errorf("refused %q", path)
		}
	}
	for _, path := range []string{"/a%09b?q=1", "/search?q=a\tb", "/search?q=1#a%09b", "/search?q=%"} {
		if Valid(path) {
			t.Errorf("accepted %q", path)
		}
	}
}

func TestHeaderSafePaths(t *testing.T) {
	for _, path := range []string{"/a b", "/a\"b", "/café", "/a<b", "/a`b"} {
		if Valid(path) {
			t.Errorf("accepted %q", path)
		}
	}
	if !Valid("/caf%C3%A9?q=a%20b") {
		t.Fatal("rejected escaped path")
	}
}
