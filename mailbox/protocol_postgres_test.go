package mailbox

import (
	"github.com/mbriggs/grail/record/pg"
	"net/http"
	"testing"
)

func postgresProtocols(t *testing.T) {
	checkRelayProtocols(t, func(t *testing.T) (http.Handler, receiptCounts) {
		db := database(t)
		return Relay{DB: pg.Wrap(db), Password: "test", MaxBytes: 512}, func(receipts, jobs *int) error {
			return db.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM grail_mailbox.inbound_emails),count(*) FROM grail_jobs.pending").Scan(receipts, jobs)
		}
	})
}
