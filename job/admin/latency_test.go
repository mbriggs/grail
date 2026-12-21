package admin_test

import (
	"bytes"
	"encoding/json"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	jobadmin "github.com/mbriggs/grail/job/admin"
)

// Supply the memoized whole-second age so the reference uses the real
// Solid Queue formatter without requiring a second Rails database.
func TestSolidQueueHumanLatency(t *testing.T) {
	t.Parallel()
	root, support := testcases.Reference(t, "GRAIL_SOLID_QUEUE_ROOT"), testcases.Reference(t, "GRAIL_ACTIVE_SUPPORT_LIB")
	seconds := []int64{0, 1, 2, 59, 60, 61, 300, 3661, 86400, 604800, 2629746, 2716146, 31556952, 31536000, 100000000, math.MaxInt64 / int64(time.Second)}
	for i := int64(1); i < 1000; i++ {
		seconds = append(seconds, i*9201479)
	}
	data, err := json.Marshal(seconds)
	if err != nil {
		t.Fatal(err)
	}
	cmd := testcases.Ruby(t.Context(), "-I"+support, "-e", `
require "active_support"
require "active_support/time"
require "json"
require ARGV.fetch(0)
puts JSON.generate(JSON.parse(STDIN.read).map do |seconds|
  q = SolidQueue::Queue.new("reports")
  q.instance_variable_set(:@latency, seconds)
  q.human_latency
end)
`, filepath.Join(root, "app/models/solid_queue/queue.rb"))
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	var labels []string
	if err := json.Unmarshal(out, &labels); err != nil {
		t.Fatal(err)
	}
	if len(labels) != len(seconds) {
		t.Fatal(len(labels))
	}
	for i, s := range seconds {
		stats := jobadmin.Stats{Latency: time.Duration(s)*time.Second + time.Microsecond}
		if got := stats.HumanLatency(); got != labels[i] {
			t.Fatalf("%d seconds: %q want %q", s, got, labels[i])
		}
	}
}
