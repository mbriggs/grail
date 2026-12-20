package localpath

import (
	"testing"
)

func TestPathSegments(t *testing.T) {
	if !Valid("/posts/1?next=../") || Valid("/posts/%2e%2e/home") {
		t.Fatal("path and query segments confused")
	}
}
