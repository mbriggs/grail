package report_test

import (
	"path/filepath"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/report"
)

func TestRailsReporter(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	ctx := t.Context()
	out, err := testcases.Ruby(ctx, "-I"+filepath.Join(root, "activesupport/lib"), "-e", `
require "active_support"
require "active_support/error_reporter"
class Capture
  def report(error, handled:, severity:, source:, context:)
    puts [handled, severity, source, context[:request]].join(" ")
  end
end
reporter = ActiveSupport::ErrorReporter.new(Capture.new)
reporter.set_context(request: "parent")
cause = RuntimeError.new("original")
begin
  raise "wrapper", cause: cause
rescue => error
  reporter.report(error, source: "application.active_job", context: {request: "child"})
  reporter.report(error)
  reporter.report(cause)
end
begin
  reporter.record { raise "failure" }
rescue RuntimeError
end
`).Output()
	if err != nil {
		t.Fatal(err, string(out))
	}
	if got := report.ReporterHistory(t); string(out) != got {
		t.Fatalf("Rails %q, Grail %q", out, got)
	}
}
