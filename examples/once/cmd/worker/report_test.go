package main

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mbriggs/grail/testdb"
)

func TestWorkerReport(t *testing.T) {
	if os.Getenv("GRAIL_ONCE_WORKER_CHILD") == "1" {
		os.Args = os.Args[:1]
		main()
		return
	}
	db := testdb.SQLite(t, os.DirFS("../../db/migrate"))
	var path string
	if err := db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO grail_jobs_pending(queue,payload,environment) VALUES('rooms.destroy',?,?)`, []byte(`"private-job-secret"`), []byte(`{"request_id":"cleanup-42"}`)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWorkerReport$")
	cmd.Env = append(os.Environ(), "GRAIL_ONCE_WORKER_CHILD=1", "GRAIL_SQLITE_PATH="+path, "VAPID_PUBLIC_KEY=", "VAPID_PRIVATE_KEY=", "RESET_KEY=", "MAX_ATTACHMENT_SIZE=")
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
	if err := db.QueryRow("SELECT (SELECT count(*) FROM grail_jobs_pending WHERE failed_at IS NOT NULL),(SELECT count(*) FROM grail_jobs_processes)").Scan(&parked, &active); err != nil || parked != 1 || active != 0 {
		t.Fatal(parked, active, err)
	}
}
