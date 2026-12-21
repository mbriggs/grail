package record

import (
	"strings"
	"testing"

	"github.com/mbriggs/grail/arel"
)

func TestExclusionWithoutKey(t *testing.T) {
	_, _, err := arel.From[*int]("public", "rows").Where(excludeRecords[int](nil, []int{1})).Build()
	if err == nil || !strings.Contains(err.Error(), "primary key") {
		t.Fatal(err)
	}
}
