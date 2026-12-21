package main

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailbox"
	"github.com/mbriggs/grail/record"
)

// Stockroom's maintenance worker polls serially. Each start catches up
// immediately. Only the polling cadence depends on the worker clock.
func replyMaintenance(db record.DB, days string, now func() time.Time) (job.Poll, error) {
	if days == "" {
		return nil, nil //nolint:nilnil // Unset retention disables the poller.
	}
	n, err := strconv.ParseUint(days, 10, 16)
	if err != nil || n == 0 {
		return nil, errors.New("STORE_INBOUND_RETENTION_DAYS must be 1 to 65535 or empty")
	}
	keep := time.Duration(n) * 24 * time.Hour
	var next time.Time
	var sweep mailbox.Sweep
	return func(ctx context.Context) (bool, error) {
		start := now()
		if start.Before(next) {
			return false, nil
		}
		next = start.Add(time.Minute)
		if sweep.Before.IsZero() {
			var timestamp time.Time
			if err := record.ScanRow(ctx, db, "SELECT statement_timestamp()", nil, &timestamp); err != nil {
				return false, err
			}
			sweep = mailbox.Sweep{Before: timestamp.Add(-keep)}
		}
		removed, err := sweep.Next(ctx, db, job.DefaultBatchSize)
		if err != nil {
			return false, err
		}
		if removed == job.DefaultBatchSize {
			next = time.Time{}
		} else {
			sweep = mailbox.Sweep{}
			next = start.Add(time.Hour)
		}
		return removed > 0, nil
	}, nil
}
