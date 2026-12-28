package job

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mbriggs/grail/internal/jobrun"
	"github.com/mbriggs/grail/record"
)

// Rate limits how often something may happen, over all processes that use the database:
//
//	var shop = job.Rate{Name: "shop", Max: 40, Per: 20 * time.Second}
//
// Up to Max calls may come at once. After that, room for one more comes back every Per/Max,
// two a second here. Any stretch of time as long as Per can so see up to twice Max.
//
// Values with the same Name share one limit, so give them the same numbers.
type Rate struct {
	Name string
	Max  int
	Per  time.Duration
}

// RateError says that a Rate has no room. A job that returns it waits as with WaitUntil.
type RateError struct {
	// Until is when to try again. It isn't a promise: others may be quicker.
	Until time.Time
	Name  string
}

func (e *RateError) Error() string { return fmt.Sprintf("job: no room in rate %q", e.Name) }

// Unwrap makes a job wait.
func (e *RateError) Unwrap() error { return &jobrun.Deferred{Until: e.Until} }

// NotApplied tells Once that nothing was called.
func (e *RateError) NotApplied() bool { return true }

// Take uses up one call, or returns a *RateError without waiting. A job can return that as it
// is. It then runs again from the top, so take first, and do what mustn't be repeated after it.
//
// Refused jobs are given times one after another, so that they don't all come back at once.
// These are hints. Nobody keeps a place, and a new job can be quicker than one that waits.
//
// Take needs a pool. In a transaction it fails, because it would hold up every other user of
// the rate until the commit.
func (r Rate) Take(ctx context.Context, db record.DB) error { return r.TakeN(ctx, db, 1) }

// TakeN uses up n calls at once, for a service that counts some calls as several.
func (r Rate) TakeN(ctx context.Context, db record.DB, n int) error {
	step, err := r.step()
	if err != nil {
		return err
	}
	if n < 1 || n > r.Max {
		return fmt.Errorf("job: can't take %d from rate %q, which has room for %d", n, r.Name, r.Max)
	}
	if nilHandle(db) {
		return errors.New("job: a rate needs a database")
	}
	if _, nested := db.(record.Tx); nested || ctx.Value(sharedTxKey{}) != nil {
		return errors.New("job: a rate can't be used in a transaction, use Handle and not HandleTx")
	}
	_, queued := Current(ctx)
	query := takeRatePostgres
	if isSQLite(db) {
		query = takeRateSQLite
	}
	for range 3 {
		var wait int64
		if err := record.ScanRow(ctx, db, query, []any{r.Name, int64(n) * step, int64(r.Max) * step, queued}, &wait); err != nil {
			return fmt.Errorf("job: rate %q: %w", r.Name, err)
		}
		if wait == 0 {
			return nil
		}
		if wait > 0 {
			return &RateError{Name: r.Name, Until: time.Now().Add(time.Duration(wait) * time.Microsecond)}
		}
	}
	return fmt.Errorf("job: the row of rate %q keeps disappearing", r.Name)
}

// step returns the microseconds that one call uses up, rounded up. Rounded down, more than Max
// calls could fit.
func (r Rate) step() (int64, error) {
	if r.Name == "" || len(r.Name) > maxKey || !validText(r.Name) {
		return 0, fmt.Errorf("job: a rate needs a name of 1 to %d bytes", maxKey)
	}
	per := r.Per.Microseconds()
	if r.Per%time.Microsecond > 0 {
		per++
	}
	if r.Max < 1 || per < int64(r.Max) || r.Per > maxRatePer {
		return 0, fmt.Errorf("job: rate %q needs a Max of at least 1, and a Per of at most a year and at least a microsecond for each call", r.Name)
	}
	return (per + int64(r.Max) - 1) / int64(r.Max), nil
}

const maxRatePer = 366 * 24 * time.Hour

// A rate is a bucket that drains with time. $2 is what the caller takes and $3 what fits, both
// in microseconds. ahead is what's in the bucket: full_us minus now.
//
// The clock is read in a sub-select, once and only after the row is locked. A time from before
// the wait for the lock could undo what others have taken since.
//
// ahead can't be more than what fits, unless the clock was set back or Per got smaller. It's
// then cut to that and saved, also for a refused caller. Otherwise all would be refused until
// the old time.
//
// The first call for a name only creates the row and answers -1, and TakeN asks again. It can
// have waited for another first call that then failed, so its own time would be old.
//
// The times given to refused jobs stay within a century, and start over if they are of no use: after such a change, or
// when room for this caller stood unused for a while. A job that comes at its time finds just
// enough room, so ordinary use doesn't get there.
const takeRate = ` ON CONFLICT(name) DO UPDATE SET (full_us,retry_us,wait_us)=(
 SELECT now_us+ahead+CASE WHEN ahead+$2<=$3 THEN $2 ELSE 0 END,
  CASE WHEN ahead+$2>$3 AND $4 THEN next_us ELSE retry_us END,
  CASE WHEN ahead+$2<=$3 THEN 0 WHEN $4 THEN next_us-now_us ELSE ahead+$2-$3 END
 FROM (SELECT now_us,ahead,retry_us,LEAST(now_us+3155760000000000,GREATEST(now_us+ahead+$2-$3,retry_us+$2)) AS next_us
  FROM (SELECT now_us,GREATEST(0,LEAST(was,$3)) AS ahead,
    CASE WHEN was>$3+1000000 OR was<$3-2*$2-2000000 THEN 0 ELSE retry_us END AS retry_us
   FROM (SELECT now_us,r.full_us-now_us AS was,r.retry_us FROM (SELECT NOW_US AS now_us) c) b) a) t)
 RETURNING wait_us`

var (
	takeRatePostgres = rateSQL("INSERT INTO grail_jobs.rates AS r(name,full_us,retry_us,wait_us) VALUES($1,0,0,-1)"+takeRate,
		"$2", "$2::bigint", "$3", "$3::bigint", "$4", "$4::boolean", "NOW_US", "(extract(epoch FROM clock_timestamp())*1000000)::bigint")
	takeRateSQLite = rateSQL("INSERT INTO grail_jobs_rates AS r(name,full_us,retry_us,wait_us) VALUES($1,0,0,-1)"+takeRate,
		"$1", "?1", "$2", "?2", "$3", "?3", "$4", "?4", "NOW_US", sqliteNow+"*1000", "GREATEST", "max", "LEAST", "min")
)

func rateSQL(query string, words ...string) string {
	return strings.NewReplacer(words...).Replace(query)
}
