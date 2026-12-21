package cache

import (
	"errors"
	"testing"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestEngineBoundary(t *testing.T) {
	if !errors.Is((Maintenance{Interval: -1}).Check(), ErrMaintenance) {
		t.Fatal("negative interval")
	}
	v := Typed(SQLite{}, Bytes{})
	if _, _, err := v.unpack([]byte("bad")); !errors.Is(err, ErrCorrupt) {
		t.Fatal(err)
	}
	m := newMemoryState[string](1024)
	m.put(&entry[string]{size: 256})
	m.used = -1
	testcases.PanicsAs[assert.Violation](t, func() { m.put(&entry[string]{size: 256}) })
}
