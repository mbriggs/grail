package inventory

import (
	"testing"
	"time"

	"github.com/mbriggs/grail/job"
)

func TestFailureNotice(t *testing.T) {
	ctx, err := job.WithEnvironment(t.Context(), job.Environment{Locale: "fr-CA", TimeZone: "America/Toronto"})
	if err != nil {
		t.Fatal(err)
	}
	b := job.BatchNotification[restockFailure]{
		BatchResult: job.BatchResult{ID: 9876, Total: 12345, Failed: 1234},
		Arguments:   restockFailure{ProductID: 4567, Name: "Thé"},
	}
	// Both instants have the same wall time. Only counts take grouping separators.
	for i, zone := range []string{"EDT", "EST"} {
		b.FinishedAt = time.Date(2025, 11, 2, 5+i, 30, 0, 0, time.UTC)
		want := "Lot 9876 terminé le 2025-11-02 à 01 h 30 " + zone + ". 1\u00a0234 avis non livrés sur 12\u00a0345. /products/4567"
		if got := failureNotice(ctx, b).Body; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
