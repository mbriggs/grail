package testcases

import (
	"fmt"
	"io"
	"os"
	"runtime"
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
	dir := t.TempDir()
	path := WriteExecutable(t, dir, "fixture", "first version")
	WriteExecutable(t, dir, "fixture", "second")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 6 || (runtime.GOOS != "windows" && info.Mode().Perm() != 0700) {
		t.Fatalf("replacement has size %d and mode %v", info.Size(), info.Mode())
	}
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
