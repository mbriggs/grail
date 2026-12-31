package job

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"syscall"
	"testing"
)

type busy struct{}

func (busy) Error() string { return "token=secret" }
func (busy) Code() int     { return 5 }

// A retry names what failed and leaves the messages out.
func TestLogCauses(t *testing.T) {
	t.Parallel()
	missing := fmt.Errorf("read secret: %w", &fs.PathError{Op: "open", Path: "/secret", Err: syscall.ENOENT})
	for _, c := range []struct {
		event Event
		want  []string
	}{
		{Event{Kind: RetryScheduled, Cause: missing}, []string{`"cause_type":"*fmt.wrapError"`, `"cause_types":"*fs.PathError syscall.Errno"`}},
		{Event{Kind: RetryScheduled, Cause: missing, Err: fmt.Errorf("save: %w", busy{})}, []string{`"error_type":"*fmt.wrapError"`, `"cause_types":"job.busy *fs.PathError syscall.Errno"`, `"error_code":5`}},
		{Event{Kind: ThreadError, Err: errors.Join(busy{})}, []string{`"cause_types":"job.busy"`}},
	} {
		var out bytes.Buffer
		LogEvents(slog.New(slog.NewJSONHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug})))(t.Context(), c.event)
		for _, want := range c.want {
			if !strings.Contains(out.String(), want) {
				t.Errorf("no %s in %s", want, out.String())
			}
		}
		if strings.Contains(out.String(), "secret") {
			t.Errorf("the message reached the log: %s", out.String())
		}
	}
}
