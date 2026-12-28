package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestJobsUsage(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"jobs:dispatch-all 0", "jobs:dispatch-all 1 extra", "jobs:release-blocked 0", "jobs:release-blocked 10 extra", "jobs:processes extra", "jobs:prune-processes extra", "jobs:batches 0", "jobs:batches a", "jobs:batches 1 extra", "jobs:effects extra", "jobs:effect-done key", "jobs:effect-release key attempt", "jobs:effect-release key attempt extra", "jobs:sweep-batches extra", "jobs:recurring extra", "jobs:dispatch", "jobs:dispatch a 0", "jobs:clear-ready a -3", "jobs:clear-ready a all", "jobs:clear-ready a 3 junk", "jobs:foo", "jobs:queues extra", "jobs:pause", "jobs:resume a b", "jobs:failures a 1", "jobs:retry a", "jobs:discard a 123", "jobs:discard a failure-0", "jobs:retry a failure-1 failure-xyz"} {
		if err := jobs(t.Context(), "", strings.Fields(s), io.Discard); err == nil || strings.Contains(err.Error(), "DATABASE_URL") {
			t.Errorf("%s: %v", s, err)
		}
	}
}

func TestJobsFailureIdentifiers(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"jobs:failures", "jobs:retry", "jobs:discard"} {
		if _, err := parseJobOptions([]string{op, "stock", "failure-1-2"}, postgresJobs); err == nil {
			t.Errorf("%s accepted a SQLite failure ID on PostgreSQL", op)
		}
		if _, err := parseJobOptions([]string{op, "stock", "failure-1"}, sqliteJobs); err == nil {
			t.Errorf("%s accepted a PostgreSQL failure ID on SQLite", op)
		}
	}
}

func TestJobsCLI(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, job.Migrations())
	ctx := t.Context()
	url := db.Config().ConnString()
	run := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := jobs(ctx, url, args, &out); err != nil {
			t.Fatal(args, err)
		}
		return strings.TrimSpace(out.String())
	}
	if _, err := db.Exec(ctx, `INSERT INTO grail_jobs.processes(supervisor,name,kind,hostname,pid,concurrency,expires_at)
 VALUES ('replica','reports','worker','local',12,3,now()-interval '1 minute')`); err != nil {
		t.Fatal(err)
	}
	if got := run("jobs:processes"); !strings.Contains(got, `"Name":"reports"`) || !strings.Contains(got, `"Expired":true`) {
		t.Fatal(got)
	}
	if got := run("jobs:prune-processes"); got != "1" {
		t.Fatal(got)
	}
	if got := run("jobs:processes"); got != "[]" {
		t.Fatal(got)
	}
	task, err := job.Recurring("daily", "@daily", job.Queue[string]("reports"), "sensitive", job.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if syncErr := (job.Scheduler{Static: []job.Task{task}}).Sync(ctx, pg.Wrap(db)); syncErr != nil {
		t.Fatal(syncErr)
	}
	if got := run("jobs:recurring"); strings.Contains(got, "sensitive") || !strings.Contains(got, `"Key":"daily"`) || !strings.Contains(got, `"LastRun":null`) {
		t.Fatal(got)
	}
	if _, startBatchErr := job.StartBatch(ctx, pg.Wrap(db), job.BatchOptions{Description: "sensitive", Metadata: "sensitive", OnFinish: job.BatchCallback{Queue: "sensitive", RequireProducer: true}}, nil); startBatchErr != nil {
		t.Fatal(startBatchErr)
	}
	if got := run("jobs:batches"); strings.Contains(got, "sensitive") || !strings.Contains(got, `"ID":1`) || !strings.Contains(got, `"AwaitingProducer":true`) {
		t.Fatal(got)
	}
	if got := run("jobs:batches", "1"); got != "[]" {
		t.Fatal(got)
	}
	if got := run("jobs:sweep-batches"); got != "0" {
		t.Fatal(got)
	}
	checkEffects(t, pg.Wrap(db), run)
	run("jobs:pause", "example")
	if got := run("jobs:queues"); got != `["example"]` {
		t.Fatal(got)
	}
	if got := run("jobs:status", "example"); !strings.Contains(got, `"Paused":true`) || !strings.Contains(got, `"Latency":0`) || !strings.Contains(got, `"HumanLatency":"0 seconds"`) {
		t.Fatal(got)
	}
	run("jobs:resume", "example")
	_, err = db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload,failed_at,last_error)
 SELECT 'example','"sensitive"',now(),E'bad\npayload' FROM generate_series(1,101)`)
	if err != nil {
		t.Fatal(err)
	}
	first := run("jobs:failures", "example")
	if strings.Contains(first, "sensitive") || len(strings.Split(first, "\n")) != 100 {
		t.Fatal("unexpected failure page")
	}
	var row struct {
		EnqueuedAt, ScheduledAt time.Time
		ID                      string
		LastError               string
		JobID                   int64
	}
	if decodeErr := json.Unmarshal([]byte(run("jobs:failures", "example", "failure-100")), &row); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if row.EnqueuedAt.IsZero() || row.ScheduledAt != row.EnqueuedAt || row.ID != "failure-101" || row.JobID != 101 || row.LastError != "bad\npayload" {
		t.Fatal(row)
	}
	if got := run("jobs:retry", "example", row.ID, "failure-1"); got != "2" {
		t.Fatal(got)
	}
	if got := run("jobs:discard", "example", row.ID, "failure-2"); got != "1" {
		t.Fatal(got)
	}
	stats, err := job.Queue[any]("example").Stats(ctx, pg.Wrap(db))
	if err != nil || stats.Paused || stats.Failed != 98 || stats.Ready != 2 {
		t.Fatal(stats, err)
	}
}

func TestJobDispatchCLI(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, job.Migrations())
	ctx := t.Context()
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload,available_at,concurrency_key,concurrency_limit,reservation_duration)
 SELECT 'digest','null',now()+interval '1 hour',decode(repeat('cd',32),'hex'),1,'1 minute' FROM generate_series(1,5);
 UPDATE grail_jobs.pending SET available_at=now();`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		want string
		args []string
	}{
		{args: []string{"jobs:dispatch", "digest", "3"}, want: "3"},
		{args: []string{"jobs:clear-ready", "digest", "1"}, want: "1"},
		{args: []string{"jobs:dispatch-all", "1"}, want: "1"},
		{args: []string{"jobs:dispatch", "digest"}, want: "1"},
		{args: []string{"jobs:dispatch-all"}, want: "0"},
	} {
		var buf bytes.Buffer
		if jobsErr := jobs(ctx, db.Config().ConnString(), tc.args, &buf); jobsErr != nil || strings.TrimSpace(buf.String()) != tc.want {
			t.Fatal(tc, buf.String(), jobsErr)
		}
	}
	stats, err := job.Queue[any]("digest").Stats(ctx, pg.Wrap(db))
	if err != nil || stats.Ready != 1 || stats.Blocked != 3 || stats.Scheduled != 0 {
		t.Fatal(stats, err)
	}
}

func TestReleaseCLI(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, job.Migrations())
	ctx := t.Context()
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload,concurrency_key,concurrency_limit,reservation_duration)
 SELECT 'digest','null',decode(repeat('cd',32),'hex'),1,'1 minute' FROM generate_series(1,3);
 UPDATE grail_jobs.pending SET reserved_until=now() WHERE slot IS NOT NULL`)
	if err != nil {
		t.Fatal(err)
	}
	for i, args := range [][]string{{"jobs:release-blocked", "1"}, {"jobs:release-blocked"}} {
		var buf bytes.Buffer
		if err := jobs(ctx, db.Config().ConnString(), args, &buf); err != nil || strings.TrimSpace(buf.String()) != []string{"1", "0"}[i] {
			t.Fatal(buf.String(), err)
		}
	}
}

func TestJobsStatusLatency(t *testing.T) {
	t.Parallel()
	db := testdb.Postgres(t, job.Migrations())
	ctx := t.Context()
	_, err := db.Exec(ctx, `INSERT INTO grail_jobs.pending(queue,payload,available_at) VALUES
 ('reports','{}',statement_timestamp()-interval '1 hour 1 minute'),
 ('reports','{}',statement_timestamp()+interval '1 hour'),
 ('other','{}',statement_timestamp()-interval '2 hours')`)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := jobs(ctx, db.Config().ConnString(), []string{"jobs:status", "reports"}, &buf); err != nil {
		t.Fatal(err)
	}
	var status struct {
		HumanLatency string
		job.Stats
	}
	if err := json.Unmarshal(buf.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Ready != 1 || status.Scheduled != 1 || status.Latency < 61*time.Minute || status.Latency >= 62*time.Minute || status.HumanLatency != status.Stats.HumanLatency() || !strings.Contains(status.HumanLatency, "1 minute") {
		t.Fatal(buf.String())
	}
}

func TestSQLiteJobRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	file := "labels ?#.db"
	app := cli{dir: dir, env: map[string]string{"GRAIL_SQLITE_PATH": file, "DATABASE_URL": "invalid"}}
	path := app.path(file)
	if err := app.run(ctx, []string{"jobs:recurring"}); err == nil {
		t.Fatal("listed tasks on a missing database")
	}
	if err := app.run(ctx, []string{"jobs:discard", "labels", "failure-1-1"}); err == nil {
		t.Fatal("missing database")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("created missing database")
	}
	runner := migrate.Runner{SQLitePath: path, Sources: []fs.FS{job.SQLiteMigrations()}}
	if err := runner.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	// Check the connection policy without racing a timer against lock acquisition.
	for _, op := range []string{"jobs:processes", "jobs:queues", "jobs:recurring", "jobs:batches", "jobs:effects", "jobs:status", "jobs:failures", "jobs:retry"} {
		t.Run(op, func(t *testing.T) {
			pool, err := sqliteJobDB(path, op)
			if err != nil {
				t.Fatal(err)
			}
			defer testcases.Close(t, pool)
			for range 2 {
				conn, err := pool.Conn(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer testcases.Close(t, conn)
				var wait int
				if scanErr := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&wait); scanErr != nil || wait != 5000 {
					t.Fatalf("busy_timeout=%d, err=%v", wait, scanErr)
				}
				_, err = conn.ExecContext(ctx, "DELETE FROM grail_jobs_pending WHERE 0")
				if (err == nil) != (op == "jobs:retry") {
					t.Fatalf("unexpected write access: %v", err)
				}
			}
		})
	}
	db, err := sqlitefile.Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	exec := func(sql string) {
		t.Helper()
		if _, execErr := db.ExecContext(ctx, sql); execErr != nil {
			t.Fatal(execErr)
		}
	}
	exec(`INSERT INTO grail_jobs_pending(queue,payload,failed_at,failures,attempts,last_error)
	VALUES ('labels',cast('sensitive' as blob),1000,1,5,'broken'),('labels',X'00',2000,2,7,'second')`)
	run := func(args string) string {
		t.Helper()
		var out bytes.Buffer
		if sqliteJobsErr := runSQLiteJobs(ctx, path, strings.Fields(args), &out); sqliteJobsErr != nil {
			t.Fatal(args, sqliteJobsErr)
		}
		return strings.TrimSpace(out.String())
	}
	exec("INSERT INTO grail_jobs_processes(supervisor,name,kind,hostname,pid,concurrency,started_at,heartbeat_at,expires_at) VALUES('group','printer','worker','localhost',42,2,1,1,2)")
	if got := run("jobs:processes"); !strings.Contains(got, `"Name":"printer"`) || !strings.Contains(got, `"Expired":true`) {
		t.Fatal(got)
	}
	if got := run("jobs:prune-processes"); got != "1" {
		t.Fatal(got)
	}
	if got := run("jobs:processes"); got != "[]" {
		t.Fatal(got)
	}
	if _, startBatchErr := job.StartBatch(ctx, sqlite.Wrap(db), job.BatchOptions{Description: "sensitive"}, nil); startBatchErr != nil {
		t.Fatal(startBatchErr)
	}
	if got := run("jobs:batches"); strings.Contains(got, "sensitive") || !strings.Contains(got, `"ID":1`) {
		t.Fatal(got)
	}
	if got := run("jobs:batches 1"); got != "[]" {
		t.Fatal(got)
	}
	if got := run("jobs:sweep-batches"); got != "0" {
		t.Fatal(got)
	}
	if got := run("jobs:recurring --help"); !strings.Contains(got, "jobs:recurring") {
		t.Fatal(got)
	}
	if got := run("jobs:recurring"); got != "[]" {
		t.Fatal(got)
	}
	task, err := job.Recurring("daily", "@daily", job.Queue[string]("labels"), "sensitive", job.Options{Priority: -3})
	if err != nil {
		t.Fatal(err)
	}
	if err := (job.Scheduler{Static: []job.Task{task}}).Sync(ctx, sqlite.Wrap(db)); err != nil {
		t.Fatal(err)
	}
	if got := run("jobs:recurring"); strings.Contains(got, "sensitive") || !strings.Contains(got, `"Key":"daily"`) || !strings.Contains(got, `"LastRun":null`) || !strings.Contains(got, `"Priority":-3`) {
		t.Fatal(got)
	}
	for range 2 {
		run("jobs:pause mail")
	}
	if got := run("jobs:queues"); got != `["labels","mail"]` {
		t.Fatal(got)
	}
	if got := run("jobs:status mail"); !strings.Contains(got, `"Paused":true`) || !strings.Contains(got, `"HumanLatency":"0 seconds"`) {
		t.Fatal(got)
	}
	for range 2 {
		run("jobs:resume mail")
	}
	if got := run("jobs:queues"); got != `["labels"]` {
		t.Fatal(got)
	}
	if got := run("jobs:status labels"); !strings.Contains(got, `"Failed":2`) {
		t.Fatal(got)
	}
	if got := run("jobs:failures labels"); strings.Contains(got, "sensitive") || !strings.Contains(got, `"ID":"failure-1-1"`) || len(strings.Split(got, "\n")) != 2 {
		t.Fatal(got)
	}
	if got := run("jobs:failures labels failure-1-1"); strings.Contains(got, "broken") || !strings.Contains(got, `"ID":"failure-2-2"`) {
		t.Fatal(got)
	}
	for _, s := range []string{"1", "failure-1", "failure-1-0", "failure-01-1", "failure-1-1 extra", "failure-1-1 failure-2--2"} {
		if err := app.run(ctx, strings.Fields("jobs:discard labels "+s)); err == nil {
			t.Fatal(s)
		}
	}
	exec("CREATE TRIGGER refuse BEFORE DELETE ON grail_jobs_pending WHEN old.id=2 BEGIN SELECT RAISE(ABORT,'busy'); END")
	if err := app.run(ctx, strings.Fields("jobs:discard labels failure-1-1 failure-2-2")); err == nil {
		t.Fatal("ignored second failure")
	}
	exec("DROP TRIGGER refuse")
	if err := app.run(ctx, strings.Fields("jobs:retry labels failure-1-1")); err != nil {
		t.Fatal(err)
	}
	var attempts int
	if err := db.QueryRowContext(ctx, "SELECT attempts FROM grail_jobs_pending WHERE id=1 AND failed_at IS NULL AND available_at BETWEEN 1 AND unixepoch('subsec')*1000").Scan(&attempts); err != nil || attempts != 0 {
		t.Fatal(attempts, err)
	}

	for _, op := range []string{"jobs:discard labels failure-1-1 failure-2-1", "jobs:discard mail failure-2-2", "jobs:retry labels failure-1-1"} {
		if got := run(op); got != "0" {
			t.Fatal(op, got)
		}
	}
	if got := run("jobs:discard labels failure-2-2 failure-2-2"); got != "1" {
		t.Fatal(got)
	}
	if got := run("jobs:failures labels"); got != "" {
		t.Fatal(got)
	}
	var remaining int
	if err := db.QueryRowContext(ctx, "SELECT id FROM grail_jobs_pending").Scan(&remaining); err != nil || remaining != 1 {
		t.Fatal(remaining, err)
	}

	exec(`INSERT INTO grail_jobs_pending(queue,payload) VALUES ('labels',X'01'),('labels',X'02'),('labels',X'03');
 CREATE TRIGGER keep_last BEFORE DELETE ON grail_jobs_pending WHEN old.id=5 BEGIN SELECT RAISE(ABORT,'printer busy'); END`)
	for _, args := range []string{"jobs:clear-ready", "jobs:clear-ready labels 0", "jobs:clear-ready labels 2 extra"} {
		if err := app.run(ctx, strings.Fields(args)); err == nil {
			t.Fatal(args)
		}
	}
	if err := app.run(ctx, strings.Fields("jobs:clear-ready labels 2")); err == nil || !strings.Contains(err.Error(), "cleared 2 jobs before failure") {
		t.Fatal(err)
	}
	exec("DROP TRIGGER keep_last")
	if got := run("jobs:clear-ready labels"); got != "2" {
		t.Fatal(got)
	}
	if got := run("jobs:queues"); got != "[]" {
		t.Fatal(got)
	}
	for _, args := range []string{"jobs:dispatch", "jobs:dispatch labels 0", "jobs:dispatch-all 0", "jobs:release-blocked -1"} {
		if err := app.run(ctx, strings.Fields(args)); err == nil {
			t.Fatal(args)
		}
	}
	for range 3 {
		if err := job.Queue[int]("labels").SubmitWith(ctx, sqlite.Wrap(db), 1, job.Options{At: time.Now().Add(time.Hour), Concurrency: job.Concurrency{Key: "printer"}}); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE grail_jobs_pending SET available_at=1")
	if got := run("jobs:dispatch labels 2"); got != "2" {
		t.Fatal(got)
	}
	if got := run("jobs:dispatch-all"); got != "1" {
		t.Fatal(got)
	}
	if got := run("jobs:release-blocked"); got != "0" {
		t.Fatal(got)
	}
	exec("UPDATE grail_jobs_pending SET reserved_until=0 WHERE reserved_until IS NOT NULL")
	if got := run("jobs:release-blocked 1"); got != "1" {
		t.Fatal(got)
	}

}

func checkEffects(t *testing.T, db record.DB, run func(...string) string) {
	t.Helper()
	// More than a page, so that old ones can't hide new ones.
	for n := range 101 {
		onceErr := job.Once(t.Context(), db, fmt.Sprintf("mail %03d", n), func(context.Context) error { return io.ErrUnexpectedEOF })
		if !errors.Is(onceErr, job.ErrOutcomeUnknown) {
			t.Fatal(onceErr)
		}
	}
	lines := strings.Split(run("jobs:effects"), "\n")
	var last struct{ Key, Attempt string }
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil || len(lines) != 101 || last.Key != "mail 100" {
		t.Fatal(len(lines), last, err)
	}
	for _, step := range []struct{ want, args string }{
		{"false", "jobs:effect-done|mail 100|another"},
		{"false", "jobs:effect-release|mail 100|another|--allow-duplicate"},
		{"true", "jobs:effect-release|mail 100|" + last.Attempt + "|--allow-duplicate"},
		{"false", "jobs:effect-done|mail 100|" + last.Attempt},
	} {
		if got := run(strings.Split(step.args, "|")...); got != step.want {
			t.Fatal(step, got)
		}
	}
	if left := strings.Split(run("jobs:effects"), "\n"); len(left) != 100 {
		t.Fatal(len(left))
	}
}

func TestSQLiteEffectsCLI(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "jobs.sqlite3")
	if err := (migrate.Runner{SQLitePath: path, Sources: []fs.FS{job.SQLiteMigrations()}}).Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	pool, err := sqlitefile.Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, pool)
	checkEffects(t, sqlite.Wrap(pool), func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if runErr := runSQLiteJobs(t.Context(), path, args, &out); runErr != nil {
			t.Fatal(args, runErr)
		}
		return strings.TrimSpace(out.String())
	})
}
