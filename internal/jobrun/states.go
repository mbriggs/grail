package jobrun

import (
	"context"
	"database/sql"
	"math"
	"strings"
	"time"

	"github.com/mbriggs/grail/record"
)

// State is what a job in the database is doing.
type State string

// The states, in the order of Stats. A job is in exactly one.
const (
	Ready     State = "ready"
	Scheduled State = "scheduled"
	Blocked   State = "blocked"
	Claimed   State = "claimed"
	Expired   State = "expired"
	Failed    State = "failed"
)

type stateRule struct {
	state State
	when  string
}

const (
	pgWaiting     = "failed_at IS NULL AND claim_token IS NULL AND NOT blocked"
	pgClaimed     = "failed_at IS NULL AND claim_token IS NOT NULL"
	pgDue         = "(available_at<=statement_timestamp() AND (concurrency_key IS NULL OR slot IS NOT NULL))"
	sqliteWaiting = "failed_at IS NULL AND token IS NULL AND admission='ready'"
	sqliteClaimed = "failed_at IS NULL AND token IS NOT NULL"
	sqliteDue     = "available_at<=" + SQLiteNow
)

// The counts and the lists use the same rules, so they agree unless something changes in between.
var pgRules = []stateRule{
	{Ready, pgWaiting + " AND " + pgDue},
	{Scheduled, pgWaiting + " AND NOT " + pgDue},
	{Blocked, "blocked"},
	{Claimed, pgClaimed + " AND NOT " + pgDue},
	{Expired, pgClaimed + " AND " + pgDue},
	{Failed, "failed_at IS NOT NULL"},
}

var sqliteRules = []stateRule{
	{Ready, sqliteWaiting + " AND " + sqliteDue},
	{Scheduled, "(" + sqliteWaiting + " AND NOT " + sqliteDue + " OR admission='scheduled')"},
	{Blocked, "admission='blocked'"},
	{Claimed, sqliteClaimed + " AND NOT " + sqliteDue},
	{Expired, sqliteClaimed + " AND " + sqliteDue},
	{Failed, "failed_at IS NOT NULL"},
}

// StateRule is the condition for a state, and false for a state that doesn't exist.
func StateRule(sqlite bool, state State) (string, bool) {
	for _, r := range rules(sqlite) {
		if r.state == state {
			return r.when, true
		}
	}
	return "", false
}

// StateColumn is an expression for the state of a row.
func StateColumn(sqlite bool) string {
	var b strings.Builder
	b.WriteString("CASE")
	for _, r := range rules(sqlite) {
		b.WriteString(" WHEN " + r.when + " THEN '" + string(r.state) + "'")
	}
	b.WriteString(" END")
	return b.String()
}

func rules(sqlite bool) []stateRule {
	if sqlite {
		return sqliteRules
	}
	return pgRules
}

// QueueStats is the numbers of one queue.
type QueueStats struct {
	Queue string
	Stats
}

// CountQueue counts one queue. AllQueues counts every queue that has a job or is paused.
func CountQueue(ctx context.Context, db record.DB, sqlite bool, queue string) (Stats, error) {
	table, pauses, arg := "grail_jobs.pending", "grail_jobs.pauses", "$1"
	if sqlite {
		table, pauses, arg = "grail_jobs_pending", "grail_jobs_pauses", "?1"
	}
	found, err := record.Collect(ctx, db, "SELECT "+arg+",EXISTS(SELECT 1 FROM "+pauses+" WHERE queue="+arg+"),"+now(sqlite)+","+
		counts(sqlite)+" FROM "+table+" WHERE queue="+arg, []any{queue}, scanStats(sqlite))
	if err != nil {
		return Stats{}, err
	}
	return found[0].Stats, nil
}

// AllQueues reads every job once, in one statement, so the queues are counted at one time.
func AllQueues(ctx context.Context, db record.DB, sqlite bool) ([]QueueStats, error) {
	table, pauses := "grail_jobs.pending", "grail_jobs.pauses"
	if sqlite {
		table, pauses = "grail_jobs_pending", "grail_jobs_pauses"
	}
	columns := make([]string, 0, len(countNames))
	for _, name := range countNames {
		columns = append(columns, "coalesce(c."+name+",0)")
	}
	return record.Collect(ctx, db, "SELECT coalesce(c.queue,p.queue),p.queue IS NOT NULL,"+now(sqlite)+","+strings.Join(columns, ",")+
		",c.oldest FROM (SELECT queue,"+counts(sqlite)+" FROM "+table+" GROUP BY queue) c FULL JOIN "+pauses+
		" p ON p.queue=c.queue ORDER BY 1", nil, scanStats(sqlite))
}

func now(sqlite bool) string {
	if sqlite {
		return SQLiteNow
	}
	return "statement_timestamp()"
}

var countNames = []string{"ready", "scheduled", "blocked_jobs", "claimed", "expired", "failed", "endless"}

// counts gives a column for each of countNames, then oldest.
func counts(sqlite bool) string {
	// A blocked job that lost its turn waits for a worker, since a claim ends that.
	finite, endless, lost := " AND isfinite(available_at)", " AND NOT isfinite(available_at)", "blocked AND lost_turn"
	if sqlite {
		finite, endless, lost = "", " AND false", "admission='blocked' AND lost_turn=1"
	}
	list := rules(sqlite)
	var b strings.Builder
	for i, r := range list {
		b.WriteString("count(*) FILTER (WHERE " + r.when + ") AS " + countNames[i] + ",")
	}
	waits := "(" + list[0].when + " OR " + list[4].when + " OR " + lost + ")"
	b.WriteString("count(*) FILTER (WHERE " + waits + endless + ") AS endless,")
	b.WriteString("min(available_at) FILTER (WHERE " + waits + finite + ") AS oldest")
	return b.String()
}

func scanStats(sqlite bool) func(record.Scanner) (QueueStats, error) {
	return func(row record.Scanner) (QueueStats, error) {
		var q QueueStats
		var endless int64
		if sqlite {
			var now int64
			var oldest sql.NullInt64
			err := row.Scan(&q.Queue, &q.Paused, &now, &q.Ready, &q.Scheduled, &q.Blocked, &q.Claimed, &q.Expired, &q.Failed, &endless, &oldest)
			if oldest.Valid {
				q.Latency = time.UnixMilli(now).Sub(time.UnixMilli(oldest.Int64))
			}
			return q, err
		}
		var now time.Time
		var oldest sql.NullTime
		err := row.Scan(&q.Queue, &q.Paused, &now, &q.Ready, &q.Scheduled, &q.Blocked, &q.Claimed, &q.Expired, &q.Failed, &endless, &oldest)
		if endless > 0 {
			q.Latency = math.MaxInt64
		} else if oldest.Valid {
			q.Latency = now.Sub(oldest.Time)
		}
		return q, err
	}
}
