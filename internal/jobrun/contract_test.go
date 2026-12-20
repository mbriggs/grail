package jobrun

import (
	"slices"
	"testing"
)

func TestQueuePrecedence(t *testing.T) {
	got, global, err := SelectQueues([]string{"mail.low", "mail*"}, []string{"mail.low", "build", "mail.high"})
	if err != nil || global || !slices.Equal(got, []string{"mail.low", "mail.high"}) {
		t.Fatal(got, global, err)
	}
}
