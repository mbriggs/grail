package web

import (
	"errors"
	"strings"
	"testing"

	"example.org/shop/internal/testapp"
	"github.com/mbriggs/grail/job/jobtest"
	"github.com/mbriggs/grail/record"
)

func TestWorkerSendsRows(t *testing.T) {
	db := testapp.Records(t)
	poll, err := NewsPoll(db)
	if err != nil {
		t.Fatal(err)
	}
	cancelled := errors.New("cancel")
	err = db.Transaction(t.Context(), func(tx record.Tx) error {
		return errors.Join(headlines.Submit(t.Context(), tx, "Withdrawn"), cancelled)
	})
	if !errors.Is(err, cancelled) {
		t.Fatal(err)
	}
	jobtest.Idle(t, poll)
	if err := headlines.Submit(t.Context(), db, "Tea & cake"); err != nil {
		t.Fatal(err)
	}
	jobtest.Work(t, poll)
	jobtest.Idle(t, poll)
	var sent int
	var payload []byte
	if err := record.ScanRow(t.Context(), db, "SELECT count(*), max(payload) FROM grail_cable_messages", nil, &sent, &payload); err != nil {
		t.Fatal(err)
	}
	if sent != 1 || !strings.Contains(string(payload), "Tea &") {
		t.Fatalf("%d messages: %s", sent, payload)
	}
}
