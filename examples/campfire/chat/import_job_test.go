package chat

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/job/jobtest"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/imports"
	"github.com/mbriggs/grail/examples/campfire/testdata"
	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/internal/testcases"
	fault "github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/testdb"
)

func importArchive(t *testing.T) *storage.Upload {
	t.Helper()
	raw := testdata.BundledDiscord(t)
	file, err := storage.SpoolUpload(bytes.NewReader(raw), "channels.zip", "application/zip", int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testcases.Close(t, file) })
	return file
}

func TestQueuedImport(t *testing.T) {
	t.Parallel()
	db, _ := importDB(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	file := importArchive(t)
	if _, err := StartImport(ctx, records, 2, file); !errors.Is(err, accounts.ErrForbidden) {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "CREATE TRIGGER stop_queue BEFORE INSERT ON grail_jobs_pending BEGIN SELECT RAISE(ABORT,'no queue'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := StartImport(ctx, records, 1, file); err == nil || !strings.Contains(err.Error(), "no queue") {
		t.Fatal(err)
	}
	checkHistory(t, db, map[string]int{"import_runs": 0, "import_parts": 0})
	if _, err := db.ExecContext(t.Context(), "DROP TRIGGER stop_queue"); err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(2)
	done := make(chan error, 2)
	var ids [2]int64
	for i := range ids {
		go func() {
			id, err := StartImport(ctx, records, 1, file)
			ids[i] = id
			done <- err
		}()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if ids[0] == 0 || ids[0] != ids[1] {
		t.Fatal(ids)
	}
	checkHistory(t, db, map[string]int{"import_runs": 1, "import_parts": 1, "grail_jobs_pending": 1})
	poll, registerErr := ImportJobs(records, 1024)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if ok, err := poll(ctx); err != nil || !ok {
		t.Fatal(ok, err)
	}
	r, err := ImportProgress(ctx, records, ids[0])
	if err != nil || r.Status != "completed" || r.Source != "discord" || r.RoomsTotal != 2 || r.RoomsImported != 2 {
		t.Fatal(r, err)
	}
	if _, err := RetryImport(ctx, events.Store{DB: records}, 1, ids[0]); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, db, map[string]int{"import_parts": 0, "grail_jobs_pending": 0, "messages": 5, "avatars": 2})
}

func TestStalledImport(t *testing.T) {
	t.Parallel()
	h := exportHistory(t, "discord")
	db, ctx := h.pool, t.Context()
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	id, err := StartImport(ctx, records, 1, importArchive(t))
	if err != nil {
		t.Fatal(err)
	}
	stale := func() {
		t.Helper()
		if _, execErr := db.ExecContext(ctx, "UPDATE import_runs SET updated_at=0 WHERE id=?", id); execErr != nil {
			t.Fatal(execErr)
		}
		r, importProgressErr := ImportProgress(ctx, records, id)
		if importProgressErr != nil || r.Failure != "stalled" {
			t.Fatal(r, importProgressErr)
		}
	}
	stale()
	first, err := claimImport(ctx, records, id, 1)
	if err != nil || first.Attempt != 1 {
		t.Fatal(first, err)
	}
	if duplicate, claimImportErr := claimImport(ctx, records, id, 2); claimImportErr != nil || duplicate.ID != 0 {
		t.Fatal(duplicate, claimImportErr)
	}
	stale()
	if progressErr := first.progress(ctx, records); !errors.Is(progressErr, errSuperseded) {
		t.Fatal(progressErr)
	}
	const refreshes = "grail_cable_messages WHERE topic='imports'"
	if _, execErr := db.ExecContext(t.Context(), "CREATE TRIGGER stop_retry BEFORE INSERT ON grail_jobs_pending BEGIN SELECT RAISE(ABORT,'no retry'); END"); execErr != nil {
		t.Fatal(execErr)
	}
	if _, retryImportErr := RetryImport(ctx, store, 1, id); retryImportErr == nil || !strings.Contains(retryImportErr.Error(), "no retry") {
		t.Fatal(retryImportErr)
	}
	checkHistory(t, db, map[string]int{refreshes: 0, "import_runs WHERE status='processing' AND updated_at=0": 1, "grail_jobs_pending": 1})
	if _, execErr := db.ExecContext(t.Context(), "DROP TRIGGER stop_retry"); execErr != nil {
		t.Fatal(execErr)
	}
	for range 2 {
		if got, retryImportErr := RetryImport(ctx, store, 1, id); retryImportErr != nil || got != id {
			t.Fatal(got, retryImportErr)
		}
	}
	checkHistory(t, db, map[string]int{"grail_jobs_pending": 2, refreshes: 1})
	second, err := claimImport(ctx, records, id, 2)
	if err != nil || second.Attempt != 2 {
		t.Fatal(second, err)
	}
	if err := first.progress(ctx, records, ImportRuns.Source.Set("slack")); !errors.Is(err, errSuperseded) {
		t.Fatalf("superseded attempt wrote progress: %v", err)
	}
	h.claim = &first
	if err := h.run(ctx); !errors.Is(err, errSuperseded) {
		t.Fatal(err)
	}
	if err := first.finish(ctx, records, nil); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, db, map[string]int{"rooms": 1, "import_parts": 1, "import_runs WHERE status='processing' AND attempt=2": 1})
	if err := second.process(ctx, records, 1024); err != nil {
		t.Fatal(err)
	}
	if err := second.finish(ctx, records, nil); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, db, map[string]int{"messages": 5, "import_parts": 0, "import_runs WHERE status='completed'": 1})
}

func TestImportFailures(t *testing.T) {
	t.Parallel()
	db, _ := importDB(t)
	records := sqlite.Wrap(db)
	store := events.Store{DB: records}
	ctx := t.Context()
	file, err := storage.SpoolUpload(strings.NewReader("not an export"), "bad.json", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, file)
	id, err := StartImport(ctx, records, 1, file)
	if err != nil {
		t.Fatal(err)
	}
	poll, registerErr := ImportJobs(records, 1024)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if ok, err := poll(ctx); err != nil || !ok {
		t.Fatal(ok, err)
	}
	checkHistory(t, db, map[string]int{"import_parts": 1, "import_runs WHERE failure='unreadable'": 1, "grail_jobs_pending": 0})
	if _, err := RetryImport(ctx, store, 2, id); !errors.Is(err, accounts.ErrForbidden) {
		t.Fatal(err)
	}
	crash := errors.New("lost archive")
	mixed := errors.Join(imports.ErrUnreadable, crash)
	for _, tc := range []struct {
		cause  error
		want   error
		reason string
	}{
		{cause: imports.ErrTooLarge, reason: "too_large", want: nil},
		{cause: crash, reason: "crashed", want: crash},
		{cause: mixed, reason: "crashed", want: mixed},
	} {
		if _, err := RetryImport(ctx, store, 1, id); err != nil {
			t.Fatal(err)
		}
		run, err := claimImport(ctx, records, id, 1)
		if err != nil {
			t.Fatal(err)
		}
		if finishErr := run.finish(ctx, records, tc.cause); !errors.Is(finishErr, tc.want) {
			t.Fatal(finishErr)
		}
		r, err := ImportProgress(ctx, records, id)
		if err != nil || r.Status != "failed" || r.Failure != tc.reason {
			t.Fatal(r, err)
		}
	}
}

func TestWaitingImport(t *testing.T) {
	t.Parallel()
	db, _ := importDB(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	id, err := StartImport(ctx, records, 1, importArchive(t))
	if err != nil {
		t.Fatal(err)
	}
	r, err := claimImport(ctx, records, id, 1)
	if err != nil {
		t.Fatal(err)
	}
	waiting, err := ImportRuns.Create(ctx, records, ImportRuns.CreatorID.Set(1), ImportRuns.ByteSize.Set(0), ImportRuns.UpdatedAt.Set(time.Now().Add(-2*stalledAfter).UnixMicro()))
	if err != nil {
		t.Fatal(err)
	}
	if other, err := claimImport(ctx, records, waiting.ID, 2); err != nil || other.ID != 0 {
		t.Fatal(other, err)
	}
	if w, err := ImportProgress(ctx, records, waiting.ID); err != nil || w.Failure != "" {
		t.Fatal(w, err)
	}
	if err := r.finish(ctx, records, imports.ErrUnreadable); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, db, map[string]int{"grail_jobs_pending": 2})
	if w, err := ImportProgress(ctx, records, waiting.ID); err != nil || w.Failure != "stalled" {
		t.Fatal(w, err)
	}
}

func TestImportTakeover(t *testing.T) {
	t.Parallel()
	db, _ := importDB(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	id, err := StartImport(ctx, records, 1, importArchive(t))
	if err != nil {
		t.Fatal(err)
	}
	first, err := claimImport(ctx, records, id, 42)
	if err != nil || first.JobID != 42 {
		t.Fatal(first, err)
	}
	if duplicate, claimImportErr := claimImport(ctx, records, id, 43); claimImportErr != nil || duplicate.ID != 0 {
		t.Fatal("another job took the live import", duplicate, claimImportErr)
	}
	next, err := claimImport(ctx, records, id, 42)
	if err != nil || next.Attempt != first.Attempt+1 {
		t.Fatal("redelivery did not acquire the import", next, err)
	}
	if progressErr := first.progress(ctx, records); !errors.Is(progressErr, errSuperseded) {
		t.Fatal("previous worker still owns the import", progressErr)
	}
	dsn, err := sqlitefile.ApplicationDSN(testdb.SQLitePath(t, db), false)
	if err != nil {
		t.Fatal(err)
	}
	lost := errors.New("lost rollback reply")
	worker := sql.OpenDB(fault.SQLiteReplies{Base: db.Driver(), DSN: dsn, Rollback: func(err error) error {
		return errors.Join(err, lost)
	}})
	workerRecords := sqlite.Wrap(worker)
	defer testcases.Close(t, worker)
	if finishErr := first.finish(ctx, workerRecords, errSuperseded); finishErr != nil {
		t.Errorf("a cleanly superseded write needs no further transaction: %v", finishErr)
	}
	err = first.finish(ctx, workerRecords, nil)
	failure, failed := errors.AsType[*record.RollbackError](err)
	if !failed || !errors.Is(failure.OpErr, errSuperseded) || errors.Is(err, errSuperseded) || !errors.Is(err, lost) {
		t.Errorf("lost failure while releasing stale claim: %v", err)
	}
	if err := first.finish(ctx, records, errors.Join(errSuperseded, lost)); !errors.Is(err, lost) {
		t.Errorf("lost failure from stale import write: %v", err)
	}
	crash := errors.New("processing failed")
	if err := first.finish(ctx, workerRecords, crash); !errors.Is(err, crash) || !errors.Is(err, lost) {
		t.Errorf("lost processing or rollback failure: %v", err)
	}
	if err := first.finish(ctx, records, nil); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, db, map[string]int{"import_runs WHERE status='processing' AND attempt=2": 1, "import_parts": 1})
}

// The archive and all rooms survived, but the final transaction did not.
// Redelivery must resume without an administrator waiting for the stall timer.
func TestImportRedelivery(t *testing.T) {
	t.Parallel()
	db, _ := importDB(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	if _, err := StartImport(ctx, records, 1, importArchive(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `CREATE TRIGGER interrupt BEFORE DELETE ON import_parts
 BEGIN SELECT RAISE(ABORT,'lost completion'); END`); err != nil {
		t.Fatal(err)
	}
	poll, registerErr := ImportJobs(records, 1024)
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	if ok, err := poll(ctx); !ok || err == nil || !strings.Contains(err.Error(), "lost completion") {
		t.Fatalf("expected failed completion, worked=%v err=%v", ok, err)
	}
	checkHistory(t, db, map[string]int{"import_runs WHERE status='processing' AND attempt=1": 1, "import_parts": 1, "messages": 5})
	if _, err := db.ExecContext(t.Context(), `DROP TRIGGER interrupt;
 CREATE TRIGGER interrupt BEFORE DELETE ON grail_jobs_pending BEGIN SELECT RAISE(ABORT,'lost ack'); END`); err != nil {
		t.Fatal(err)
	}
	jobtest.MakeDue(t, records, importQueue)
	if ok, err := poll(ctx); !ok || err == nil || !strings.Contains(err.Error(), "lost ack") {
		t.Fatal(ok, err)
	}
	checkHistory(t, db, map[string]int{"import_runs WHERE status='completed' AND attempt=2": 1, "import_parts": 0, "messages": 5, "grail_jobs_pending": 1})
	if _, err := db.ExecContext(t.Context(), "DROP TRIGGER interrupt"); err != nil {
		t.Fatal(err)
	}
	jobtest.ExpireLeases(t, records, importQueue)
	jobtest.Work(t, poll)
	jobtest.Idle(t, poll)
	checkHistory(t, db, map[string]int{"import_runs WHERE status='completed' AND attempt=2": 1, "import_parts": 0, "messages": 5, "grail_jobs_pending": 0})
}

func TestImportStorageFailure(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	add := func(name string, data []byte) {
		t.Helper()
		f, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	add("general.json", []byte(`{"guild":{"id":"100","name":"Makers"},"channel":{"id":"200","type":"GuildTextChat","name":"general"},
 "messages":[{"id":"300","timestamp":"2024-03-01T09:00:00Z","author":{"id":"1","name":"Mira"},"attachments":[{"fileName":"notes.txt","url":"notes.txt"}]}]}`))
	add("notes.txt", bytes.Repeat([]byte("a"), 2*partSize))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	for name, pos := range map[string]int{"directory": 2, "attachment": 1} {
		t.Run(name, func(t *testing.T) {
			db, _ := importDB(t)
			ctx := t.Context()
			records := sqlite.Wrap(db)
			id, err := StartImport(ctx, records, 1, upload("export.zip", b.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			var data []byte
			if err := db.QueryRowContext(t.Context(), "DELETE FROM import_parts WHERE position=? RETURNING data", pos).Scan(&data); err != nil {
				t.Fatal(err)
			}
			poll, registerErr := ImportJobs(records, 3*partSize)
			if registerErr != nil {
				t.Fatal(registerErr)
			}
			if ok, err := poll(ctx); !ok || !errors.Is(err, sql.ErrNoRows) {
				t.Fatal(ok, err)
			}
			checkHistory(t, db, map[string]int{"import_runs WHERE failure='crashed'": 1, "messages": 0, "import_parts": 2})
			if _, err := db.ExecContext(t.Context(), "INSERT INTO import_parts VALUES(?,?,?)", id, pos, data); err != nil {
				t.Fatal(err)
			}
			if _, err := RetryImport(ctx, events.Store{DB: records}, 1, id); err != nil {
				t.Fatal(err)
			}
			if ok, err := poll(ctx); !ok || err != nil {
				t.Fatal(ok, err)
			}
			checkHistory(t, db, map[string]int{"import_runs WHERE status='completed'": 1, "messages": 1, "message_file_parts": 2, "import_parts": 0})
		})
	}
}

func TestIncompleteImportStageCleaned(t *testing.T) {
	t.Parallel()
	db, _ := importDB(t)
	records := sqlite.Wrap(db)
	file := importArchive(t)
	// A short source must not leave a runnable import or retained chunks.
	file.Size += partSize
	if _, err := StartImport(t.Context(), records, 1, file); err == nil {
		t.Fatal("accepted truncated archive")
	}
	checkHistory(t, db, map[string]int{"import_runs": 0, "import_parts": 0, "grail_jobs_pending": 0})
	file.Size -= partSize
	if _, err := StartImport(t.Context(), records, 1, file); err != nil {
		t.Fatal(err)
	}
	checkHistory(t, db, map[string]int{"import_runs": 1, "import_parts": 1, "grail_jobs_pending": 1})
}

func TestImportClaimWaitsForCompleteStage(t *testing.T) {
	t.Parallel()
	db, _ := importDB(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	staged, err := ImportRuns.Create(ctx, records, ImportRuns.CreatorID.Set(1), ImportRuns.ByteSize.Set(3), ImportRuns.UpdatedAt.Set(time.Now().UnixMicro()), ImportRuns.Status.Set("failed"), ImportRuns.Failure.Set("staging"))
	if err != nil {
		t.Fatal(err)
	}
	if current, e := RunningImport(ctx, records); e != nil || current != nil {
		t.Fatal(current, e)
	}
	id := staged.ID
	run, err := claimImport(ctx, records, id, 1)
	if err != nil || run.ID != 0 {
		t.Fatalf("claimed incomplete stage: %#v %v", run, err)
	}
	if err = writeImportPart(ctx, records, id, 0, []byte("abc")); err != nil {
		t.Fatal(err)
	}
	if _, err = ImportRuns.Update(ctx, records, id, ImportRuns.Status.Set("pending"), ImportRuns.Failure.Set("")); err != nil {
		t.Fatal(err)
	}
	run, err = claimImport(ctx, records, id, 1)
	if err != nil || run.ID != id {
		t.Fatalf("complete stage: %#v %v", run, err)
	}
}

// Ten slow files in one message took longer than the claim lasts, and the import then gave
// up without a word because it thought that another worker had it.
func TestImportKeepsClaimDuringDownloads(t *testing.T) {
	t.Parallel()
	db, _ := importDB(t)
	records := sqlite.Wrap(db)
	ctx := t.Context()
	id, err := StartImport(ctx, records, 1, importArchive(t))
	if err != nil {
		t.Fatal(err)
	}
	r, err := claimImport(ctx, records, id, 42)
	if err != nil {
		t.Fatal(err)
	}
	h := history{db: records, claim: &r, fetch: func(ctx context.Context, _ string, _ imports.File) (*storage.Upload, error) {
		// Six minutes pass.
		_, err := db.ExecContext(ctx, "UPDATE import_runs SET updated_at=updated_at-360000000")
		return nil, err
	}}
	for range 3 {
		if _, err := h.download(ctx, "", imports.File{}, 10); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.progress(ctx, records); err != nil {
		t.Fatal(err)
	}
	if _, err := claimImport(ctx, records, id, 42); err != nil {
		t.Fatal(err)
	}
	if _, err := h.download(ctx, "", imports.File{}, 10); !errors.Is(err, errSuperseded) {
		t.Fatal("went on downloading after another worker took over:", err)
	}
}
