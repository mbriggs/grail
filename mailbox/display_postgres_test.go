//go:build !grail_sqlite

package mailbox

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
)

func assignedTickets(t *testing.T) (record.DB, []int64) {
	t.Helper()
	ctx, db := t.Context(), database(t)
	if _, err := db.Exec(ctx, ticketSchema); err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for i := 1; i <= 2; i++ {
		if fresh, err := Receive(ctx, db, deskMessage(t, i)); err != nil || !fresh {
			t.Fatal(fresh, err)
		}
		if worked, err := (Router{}).ProcessOne(ctx, db, routeMessage); err != nil || !worked {
			t.Fatal(worked, err)
		}
		var ticket int64
		if err := db.QueryRow(ctx, "UPDATE tickets SET agent=$1 WHERE agent IS NULL RETURNING id", i).Scan(&ticket); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, ticket)
	}
	return db, ids
}

func TestBrowserTicketImages(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	db, ids := assignedTickets(t)
	mux := http.NewServeMux()
	desk := ticketDesk(t, db, 1)
	mux.Handle("GET /tickets/{ticket}", desk)
	mux.Handle("GET /tickets/{ticket}/images/{id}", desk)
	mux.HandleFunc("POST /reassign", func(w http.ResponseWriter, r *http.Request) {
		if _, err := db.Exec(r.Context(), "UPDATE tickets SET agent=3-agent"); err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(204)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	timeout, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := testcases.Node(timeout, "testdata/tickets.mjs", server.URL, fmt.Sprint("/tickets/", ids[0]), fmt.Sprint("/tickets/", ids[1]))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
