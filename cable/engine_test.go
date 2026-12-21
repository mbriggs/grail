package cable

import (
	"errors"
	"testing"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestEngineBoundary(t *testing.T) {
	if !errors.Is((&Listener{}).Check(), errListener) {
		t.Fatal("missing reader")
	}
	var r readResult
	pos := int64(1)
	r.add(1, 2, &pos, nil)
	if !errors.Is(r.err, ErrGap) {
		t.Fatal(r.err)
	}
	var sub Subscription
	if err := sub.queueBatch([]Message{{Position: 1}, {Position: 3}}); !errors.Is(err, ErrGap) || len(sub.pending) != 0 {
		t.Fatal("accepted partial history", err)
	}
	batch := []Message{{Position: 1}}
	if err := sub.queueBatch(batch); err != nil {
		t.Fatal(err)
	}
	batch[0].Position = 100
	sub.takePending()
	sub.pending = []Message{{Position: 1}}
	testcases.PanicsAs[assert.Violation](t, func() { sub.takePending() })
}
