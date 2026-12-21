package cache

import (
	"errors"
	"testing"
)

func TestEngineBoundary(t *testing.T) {
	if !errors.Is((Maintenance{Interval: -1}).Check(), ErrMaintenance) {
		t.Fatal("negative interval")
	}
	v := Typed(Store{}, Bytes{})
	if _, _, err := v.unpack([]byte("bad")); !errors.Is(err, ErrCorrupt) {
		t.Fatal(err)
	}
}
