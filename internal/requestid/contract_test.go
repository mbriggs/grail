package requestid

import (
	"testing"
)

func TestNestedRequests(t *testing.T) {
	parent := With(t.Context(), "a")
	child := With(parent, "b")
	if Get(parent) != "a" || Get(child) != "b" || Get(t.Context()) != "" {
		t.Fatal("request ID escaped its scope")
	}
}
