package sqlrow

import (
	"testing"
	"time"
)

func TestTimestampOffset(t *testing.T) {
	got, ok := ParseTimestamp("2024-02-29 23:59:00-05:00")
	if !ok || got.UTC().Format(time.RFC3339) != "2024-03-01T04:59:00Z" {
		t.Fatal(got, ok)
	}
}
