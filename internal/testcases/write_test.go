package testcases

import (
	"fmt"
	"io"
	"strings"
	"testing"
)

type writeReport struct {
	testing.TB
	message string
}

func (r *writeReport) Errorf(format string, args ...any) {
	r.message = fmt.Sprintf(format, args...)
}

type interruptedWrite struct {
	err error
}

func (w interruptedWrite) Write([]byte) (int, error) { return 1, w.err }

func TestFixtureWrite(t *testing.T) {
	var dst strings.Builder
	WriteString(t, &dst, "café")
	if dst.String() != "café" {
		t.Fatal(dst.String())
	}
	for _, cause := range []error{nil, io.ErrClosedPipe} {
		report := &writeReport{TB: t}
		WriteString(report, interruptedWrite{cause}, "café")
		want := cause
		if want == nil {
			want = io.ErrShortWrite
		}
		if !strings.Contains(report.message, "1/5 bytes") || !strings.Contains(report.message, want.Error()) {
			t.Fatalf("partial write lost its cause: %q", report.message)
		}
	}
}
