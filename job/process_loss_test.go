package job

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
)

// Solid Queue parks claims when pruning a dead process. Grail fences
// execution by an independent lease (see TestExecSupervisor).
func TestSolidQueueProcessLoss(t *testing.T) {
	t.Parallel()
	queue := testcases.Reference(t, "GRAIL_SOLID_QUEUE_ROOT")
	rails := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	db := testdb.Postgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	run := func(mode string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "ruby", "-I"+filepath.Join(queue, "lib"),
			"-I"+filepath.Join(rails, "activesupport/lib"), "-I"+filepath.Join(rails, "activemodel/lib"),
			"-I"+filepath.Join(rails, "activerecord/lib"), "-I"+filepath.Join(rails, "activejob/lib"), "testdata/process_loss.rb", mode)
		cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+db.Config().ConnString())
		return cmd.CombinedOutput()
	}
	out, err := run("claim")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("claim: %v %s", err, out)
	}
	out, err = run("recover")
	if err != nil || strings.TrimSpace(string(out)) != "claimed 64, pruned 64, retried 32, discarded 32" {
		t.Fatalf("recover: %v %s", err, out)
	}
}

func TestSolidQueueCheck(t *testing.T) {
	t.Parallel()
	queue := testcases.Reference(t, "GRAIL_SOLID_QUEUE_ROOT")
	rails := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	db := testdb.Postgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ruby", "-I"+filepath.Join(queue, "lib"),
		"-I"+filepath.Join(rails, "activesupport/lib"), "-I"+filepath.Join(rails, "activemodel/lib"),
		"-I"+filepath.Join(rails, "activerecord/lib"), "-I"+filepath.Join(rails, "activejob/lib"), "testdata/configuration.rb")
	cmd.Env = append(os.Environ(), "GRAIL_TEST_URL="+db.Config().ConnString())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	var s Supervisor
	w := Worker{Queues: []Poll{func(context.Context) (bool, error) { panic("check polled") }}}
	results := []bool{s.Check(w.Process("labels")) == nil, s.Check() == nil}
	w.Concurrency = 50
	results = append(results, s.Check(w.Process("labels")) == nil)
	for _, spec := range []string{"every day at 9am", "not a schedule"} {
		task, err := Recurring("daily", spec, Queue[int]("labels"), 7, Options{})
		results = append(results, err == nil && s.Check(Scheduler{Static: []Task{task}}.Process("clock")) == nil)
	}
	var got []string
	for _, ok := range results {
		got = append(got, strconv.FormatBool(ok))
	}
	if strings.Join(got, ",") != strings.TrimSpace(string(out)) {
		t.Fatalf("Go %v, Solid Queue %s", got, out)
	}
}
