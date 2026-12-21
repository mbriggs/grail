package job

import (
	"context"
	"errors"
	"testing"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestEngineBoundary(t *testing.T) {
	if !errors.Is((Worker{Concurrency: -1}).Check(), errWorkerConfiguration) {
		t.Fatal("negative concurrency")
	}
	w := Worker{Queues: []Poll{func(context.Context) (bool, error) { return false, nil }}}
	if err := w.Check(); err != nil {
		t.Fatal(err)
	}
	plan := w.plan()
	plan.slots = 0
	testcases.PanicsAs[assert.Violation](t, plan.check)
}
