package localpath

import (
	"testing"
)

func TestPathSegments(t *testing.T) {
	if !Valid("/posts/1?next=../") || Valid("/posts/%2e%2e/home") {
		t.Fatal("path and query segments confused")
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
