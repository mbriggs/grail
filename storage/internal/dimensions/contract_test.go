package dimensions

import (
	"testing"
)

func TestThumbnailRounding(t *testing.T) {
	if w, h := Fit(1, 4096, 32, 32); w != 1 || h != 32 {
		t.Fatal(w, h)
	}
	if w, h := Fit(3, 2, 32, 32); w != 3 || h != 2 {
		t.Fatal(w, h)
	}
}
