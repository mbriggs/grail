package job_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

// A callback panic is usually converted into an error. An invariant failure
// must reach the HTTP reporter with the original value and stack.
func TestViolationReporting(t *testing.T) {
	var event report.Event
	ctx := report.WithSubscriber(t.Context(), "capture", func(_ context.Context, e report.Event) { event = e })
	worker := job.Worker{
		Queues: []job.Poll{func(context.Context) (bool, error) { return false, nil }},
		Lifecycle: job.Lifecycle{Start: []job.ProcessHook{func(context.Context, job.ProcessInfo) error {
			assert.That(false, "job: inconsistent lifecycle")
			return nil
		}}},
	}
	handler := web.ReportErrors(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if err := worker.Drain(r.Context()); err != nil {
			t.Error(err)
		}
	}))
	defer func() {
		v, ok := recover().(assert.Violation)
		if !ok || v.Msg != "job: inconsistent lifecycle" || !errtree.Exact(event.Err, v) || event.Handled || !bytes.Contains(event.Stack, []byte("invokeProcessHook")) {
			t.Errorf("recovered %v, reported %v, handled %v\n%s", v, event.Err, event.Handled, event.Stack)
		}
	}()
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "GET", "/", nil))
}
