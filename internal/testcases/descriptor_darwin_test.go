package testcases

import (
	"os"
	"strconv"
	"testing"
)

func TestDescriptorSnapshot(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	name := strconv.FormatUint(uint64(r.Fd()), 10)
	if !descriptorOpen(name) {
		t.Error("missing pipe")
	}
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
	if descriptorOpen(name) || descriptorOpen("invalid") {
		t.Fatal("counted a closed slot")
	}
}
