package chat

import (
	"database/sql/driver"
	"os"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/testdb"
	modernc "modernc.org/sqlite"
)

// Stop the actual polling worker inside the named SQL statement. The one
// application connection owns the temporary trigger, so neither it nor the
// checkpoint function can be present on the parent's recovery connection.
func importUntilKill(t *testing.T, path, phase string) {
	t.Helper()
	ctx := t.Context()
	if err := modernc.RegisterScalarFunction("pause_import", 0, func(_ *modernc.FunctionContext, _ []driver.Value) (driver.Value, error) {
		return nil, testcases.AwaitKill(ctx)
	}); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	var trigger string
	switch phase {
	case "message":
		trigger = `CREATE TEMP TRIGGER stop_import AFTER INSERT ON main.messages
            WHEN (SELECT count(*) FROM messages) = 2 BEGIN SELECT pause_import(); END`
	case "archive":
		trigger = `CREATE TEMP TRIGGER stop_import AFTER DELETE ON main.import_parts
            BEGIN SELECT pause_import(); END`
	case "acknowledgement":
		trigger = `CREATE TEMP TRIGGER stop_import AFTER DELETE ON main.grail_jobs_pending
            WHEN OLD.queue='campfire.import' BEGIN SELECT pause_import(); END`
	default:
		t.Fatalf("unexpected phase %q", phase)
	}
	if _, err = db.Exec(ctx, trigger); err != nil {
		t.Fatal(err)
	}
	poll, err := ImportJobs(db, 1024)
	if err != nil {
		t.Fatal(err)
	}
	worked, err := poll(ctx)
	t.Fatalf("worker returned before checkpoint: worked=%t, error=%v", worked, err)
}

func TestImportCrash(t *testing.T) {
	if path := os.Getenv("GRAIL_KILL_IMPORT"); path != "" {
		importUntilKill(t, path, os.Getenv("GRAIL_IMPORT_PHASE"))
		return
	}
	for _, phase := range []string{"message", "archive", "acknowledgement"} {
		t.Run(phase, func(t *testing.T) {
			ctx := t.Context()
			db := exportHistory(t, "discord").pool
			records := sqlite.Wrap(db)
			id, err := StartImport(ctx, records, 1, importArchive(t))
			if err != nil {
				t.Fatal(err)
			}
			if err = testcases.KillChild(ctx, "TestImportCrash", "GRAIL_KILL_IMPORT="+testdb.SQLitePath(t, db), "GRAIL_IMPORT_PHASE="+phase); err != nil {
				t.Fatal(err)
			}
			checkHistory(t, db, map[string]int{"grail_jobs_pending WHERE queue='campfire.import' AND token IS NOT NULL": 1})
			attempts := int64(2)
			switch phase {
			case "message":
				checkHistory(t, db, map[string]int{"messages": 1, "import_parts": 1, "import_runs WHERE status='processing' AND attempt=1": 1})
			case "archive":
				checkHistory(t, db, map[string]int{"messages": 5, "import_parts": 1, "import_runs WHERE status='processing' AND attempt=1": 1})
			case "acknowledgement":
				checkHistory(t, db, map[string]int{"messages": 5, "import_parts": 0, "import_runs WHERE status='completed' AND attempt=1": 1})
				attempts = 1
			}
			poll, err := ImportJobs(records, 1024)
			if err != nil {
				t.Fatal(err)
			}
			if worked, pollErr := poll(ctx); worked || pollErr != nil {
				t.Fatalf("reclaimed live lease: %t, %v", worked, pollErr)
			}
			if _, err = db.ExecContext(ctx, "UPDATE grail_jobs_pending SET available_at=0 WHERE queue='campfire.import'"); err != nil {
				t.Fatal(err)
			}
			for _, want := range []bool{true, false} {
				if worked, pollErr := poll(ctx); worked != want || pollErr != nil {
					t.Fatalf("after expiry: worked=%t, want %t, error=%v", worked, want, pollErr)
				}
			}
			run, err := ImportProgress(ctx, records, id)
			if err != nil || run.Status != "completed" || run.Attempt != attempts || run.RoomsImported != 2 || run.RoomsTotal != 2 {
				t.Fatalf("resume: %+v, %v", run, err)
			}
			checkHistory(t, db, map[string]int{
				"grail_jobs_pending": 0, "import_parts": 0, "messages": 5, "rooms": 2, "users": 4, "boosts": 2, "avatars": 2,
				"rooms WHERE name='general' AND messages_count=5":       1,
				"message_file_parts WHERE data=CAST('Ship it' AS BLOB)": 1,
			})
			checkAttribution(t, db, 2, "Mira Lund,Otto,Otto,CI,Otto", "👍 Otto,:partyparrot: Mira Lund")
		})
	}
}
