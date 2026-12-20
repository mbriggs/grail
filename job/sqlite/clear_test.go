package sqlitejob

import (
	"testing"
	"time"
)

func TestClearAdmissions(t *testing.T) {
	ctx := t.Context()
	db, other := openQueue(t)
	const q Queue[int] = "labels"
	if err := q.Pause(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	// Both re-admissions have the exact same eligibility time as the originals.
	exec(`INSERT INTO grail_jobs_pending(id,queue,payload,available_at,token,failed_at,failures) VALUES
 (1,'labels',X'31',1,NULL,NULL,0),
 (2,'labels',X'32',1,NULL,NULL,0),
 (3,'labels',X'33',1,NULL,1,1),
 (4,'labels',X'34',1,'expired',NULL,0),
 (5,'labels',X'35',1,NULL,NULL,0),
 (6,'mail',X'36',1,NULL,NULL,0),
 (7,'labels',X'37',1,NULL,1,1),
 (8,'labels',X'38',4102444800000,'live',NULL,0);
 CREATE TRIGGER replace_ready AFTER DELETE ON grail_jobs_pending WHEN old.id=1 BEGIN
 UPDATE grail_jobs_pending SET token='worker' WHERE id=2;
 UPDATE grail_jobs_pending SET token=NULL,available_at=1 WHERE id=2;
 UPDATE grail_jobs_pending SET failed_at=NULL,available_at=1 WHERE id=3;
 INSERT INTO grail_jobs_pending(queue,payload,available_at) VALUES('labels',X'39',1);
 END`)
	if err := q.SubmitWith(ctx, other, 10, Options{At: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if n, err := q.ClearReadyInBatches(ctx, other, 1); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	var ids string
	if err := db.QueryRowContext(ctx, "SELECT group_concat(id,',' ORDER BY id) FROM grail_jobs_pending").Scan(&ids); err != nil || ids != "2,3,4,6,7,8,9,10" {
		t.Fatal(ids, err)
	}
	if n, err := q.ClearReady(ctx, db); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	s, err := q.Stats(ctx, other)
	if err != nil || !s.Paused || s.Ready != 0 || s.Expired != 1 || s.Claimed != 1 || s.Failed != 1 || s.Scheduled != 1 {
		t.Fatal(s, err)
	}
}
