package closures

import "testing"

func TestCall(t *testing.T) {
	first, _ := Pair()
	if !Build()() || first() != 1 {
		t.Fatal("unexpected fixture result")
	}
}
