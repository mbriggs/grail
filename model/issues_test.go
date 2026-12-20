package model_test

import (
	"errors"
	"fmt"
	"github.com/mbriggs/grail/model"
	"slices"
	"testing"
)

func TestValidationCauses(t *testing.T) {
	var issues model.Errors[struct{}]
	issues.AddBase("closed", "Closed")
	err := issues.Err()
	seq, ok := model.Issues(fmt.Errorf("save: %w", err))
	if !ok {
		t.Fatal("lost validation")
	}
	if got := slices.Collect(seq); len(got) != 1 || got[0].Code != "closed" {
		t.Fatal(got)
	}
	failure := errors.New("rollback")
	for _, e := range []error{nil, failure, errors.Join(err, failure)} {
		if _, ok := model.Issues(e); ok {
			t.Fatal("unexpected validation", e)
		}
	}
}
