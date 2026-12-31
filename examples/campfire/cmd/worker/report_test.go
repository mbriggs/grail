package main

import (
	"bufio"
	"context"
	"maps"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/campfire/internal/testapp"
	"github.com/mbriggs/grail/internal/testcases"
	jobadmin "github.com/mbriggs/grail/job/admin"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
)

func TestWorkerReport(t *testing.T) {
	if os.Getenv("GRAIL_CAMPFIRE_WORKER_CHILD") == "1" {
		os.Args = os.Args[:1]
		main()
		return
	}
	db := testapp.Database(t)
	path := testdb.SQLitePath(t, db)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO grail_jobs_pending(queue,payload,environment) VALUES('rooms.destroy',?,?)`, []byte(`"private-job-secret"`), []byte(`{"request_id":"cleanup-42"}`)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := testcases.Reexec(ctx, "-test.run=^TestWorkerReport$")
	cmd.Env = append(os.Environ(), "GRAIL_CAMPFIRE_WORKER_CHILD=1", "GRAIL_ENV=test", "GRAIL_SQLITE_PATH="+path, "JOB_CONCURRENCY=3", "VAPID_PUBLIC_KEY=", "VAPID_PRIVATE_KEY=", "RESET_KEY=", "MAX_ATTACHMENT_SIZE=")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	logs := bufio.NewScanner(stderr)
	var report string
	for logs.Scan() {
		line := logs.Text()
		if strings.Contains(line, "private-job-secret") {
			t.Error("logged private job payload")
		}
		if report == "" && strings.Contains(line, "source=application.active_job") {
			report = line
			processes, err := jobadmin.Processes(ctx, sqlite.Wrap(db))
			counts := make(map[string]int)
			for _, p := range processes {
				counts[p.Name] = p.Concurrency
			}
			want := map[string]int{"default": 3, "transcoding": 1, "webhooks": 1, "imports": 1}
			if err != nil || len(processes) != len(want) || !maps.Equal(counts, want) {
				t.Errorf("worker concurrency %v, want %v (err %v)", counts, want, err)
			}
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Error(err)
			}
		}
	}
	if err := logs.Err(); err != nil {
		cancel()
		t.Error(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Error(err)
	}
	for _, field := range []string{"source=application.active_job", "queue=rooms.destroy", "attempt=1", "job_id=1", "request_id=cleanup-42"} {
		if !strings.Contains(report, field) {
			t.Errorf("missing %s in %q", field, report)
		}
	}
	var parked, active int
	if err := db.QueryRowContext(t.Context(), "SELECT (SELECT count(*) FROM grail_jobs_pending WHERE failed_at IS NOT NULL),(SELECT count(*) FROM grail_jobs_processes)").Scan(&parked, &active); err != nil || parked != 1 || active != 0 {
		t.Fatal(parked, active, err)
	}
}
