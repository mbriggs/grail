package mailbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/mail"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func TestMIMEDelivery(t *testing.T) {
	ctx, db := t.Context(), database(t)
	body, data := "Your order\n茶", bytes.Repeat([]byte{0, 255}, 60)
	wire, err := receiptMessage(body, data).Encode(time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	for _, fresh := range []bool{true, false} {
		if got, err := Receive(ctx, pg.Wrap(db), wire); err != nil || got != fresh {
			t.Fatal(got, err)
		}
	}
	calls := 0
	handle := func(_ context.Context, _ record.Tx, msg *mail.Message) error {
		calls++
		checkReceipt(t, msg, body, data)
		incoming, err := mail.ReadMessage(bytes.NewReader(wire))
		if err != nil {
			t.Fatal(err)
		}
		parts, err := (MIME{MaxBytes: len(wire), MaxBodyBytes: int64(len(wire))}).Decode(incoming)
		if err != nil || len(parts) != 2 || parts[1].Name != "receipt.bin" || !bytes.Equal(parts[1].Data, data) {
			t.Fatal("incoming MIME round trip", err)
		}

		return nil
	}
	for _, want := range []bool{true, false} {
		if worked, err := (Router{}).ProcessOne(ctx, pg.Wrap(db), handle); err != nil || worked != want {
			t.Fatal(worked, err)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestTicketDelivery(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), database(t)
	if _, err := db.Exec(ctx, ticketSchema); err != nil {
		t.Fatal(err)
	}
	relay := Relay{DB: pg.Wrap(db), Password: "secret", MaxBytes: 1 << 20}
	post := func(raw []byte) {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), "POST", "https://shop.test/inbound", bytes.NewReader(raw))
		r.SetBasicAuth("actionmailbox", relay.Password)
		r.Header.Set("Content-Type", "message/rfc822")
		w := httptest.NewRecorder()
		relay.ServeHTTP(w, r)
		if w.Code != 204 {
			t.Fatal(w.Code)
		}
	}
	check := func(raw []byte, status string, tickets, parts int) {
		t.Helper()
		var got string
		var n, p int
		err := db.QueryRow(ctx, `SELECT status,(SELECT count(*) FROM tickets),(SELECT count(*) FROM ticket_parts)
  FROM grail_mailbox.inbound_emails WHERE source=$1`, raw).Scan(&got, &n, &p)
		if err != nil || got != status || n != tickets || p != parts {
			t.Fatalf("want %s %d/%d, got %s %d/%d: %v", status, tickets, parts, got, n, p, err)
		}
	}
	router := Router{Attempts: 2, Wait: job.Fixed(0, 0)}
	wire, want := ticketMessage(t, true, 4)
	truncated := wire[:bytes.LastIndex(wire, []byte("\r\n--"))]

	msg := receiptMessage("too many", nil)
	msg.To[0].Address = "tickets@example.org"
	msg.Attachments = slices.Repeat(msg.Attachments, 7)
	many, err := msg.Encode(time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	badName := []byte("To: tickets@example.org\r\nContent-Disposition: attachment; filename*=utf-8''bad%00name\r\n\r\ncontent")
	inline := relatedMessage(t, "photo")
	gmail := bytes.ReplaceAll(inline, []byte("photo@shop.test"), []byte("ii_abc123"))
	if gmailParts, gmailErr := readTicket(gmail); gmailErr != nil || len(gmailParts) == 0 || gmailParts[len(gmailParts)-1].CID != "ii_abc123" {
		t.Fatal(gmailParts, gmailErr)
	}
	badID := bytes.Replace(inline, []byte("<photo@shop.test>"), []byte("<bad id>"), 1)
	duplicateHeader := bytes.Replace(inline, []byte("<photo@shop.test>"), []byte("<photo@shop.test>\r\nContent-ID: <photo@shop.test>"), 1)
	unrelated := bytes.Replace(inline, []byte("multipart/related"), []byte("multipart/mixed"), 1)
	two := relatedMessage(t, "first", mailer.Attachment{Name: "second.png", Type: "image/png", Data: []byte("second"), ContentID: "other@shop.test"})
	duplicatePart := bytes.Replace(two, []byte("<other@shop.test>"), []byte("<photo@shop.test>"), 1)
	// Fail the second body after the first has already been stored.
	badText := bytes.Replace(deskMessage(t, 2), []byte("=92=83"), []byte("=82=20"), 1)
	rejected := [][]byte{truncated, many, badName, badID, duplicateHeader, unrelated, duplicatePart, badText}
	for _, bad := range rejected {
		post(bad)
		if worked, processOneErr := router.ProcessOne(ctx, pg.Wrap(db), routeMessage); !worked || processOneErr != nil {
			t.Fatal(worked, processOneErr)
		}
		check(bad, "bounced", 0, 0)
	}
	post(wire)
	checkParts := func(q pg.DB) {
		t.Helper()
		rows, queryErr := q.Query(ctx, "SELECT kind,filename AS name,cid,data FROM ticket_parts ORDER BY position")
		if queryErr != nil {
			t.Fatal(queryErr)
		}
		got, queryErr := pgx.CollectRows(rows, pgx.RowToStructByName[Part])
		if queryErr != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("ticket parts: %v %v", got, queryErr)
		}
	}
	abort := errors.New("interrupt after attachment insert")
	worked, err := router.ProcessOne(ctx, pg.Wrap(db), func(ctx context.Context, tx record.Tx, msg *mail.Message) error {
		if routeMessageErr := routeMessage(ctx, tx, msg); routeMessageErr != nil {
			return routeMessageErr
		}
		native, unwrapErr := pg.Unwrap(tx)
		if unwrapErr != nil {
			return unwrapErr
		}
		checkParts(native)
		return abort
	})
	if !worked || !errors.Is(err, abort) {
		t.Fatal(worked, err)
	}
	check(wire, "pending", 0, 0)
	post(wire)
	if worked, err := router.ProcessOne(ctx, pg.Wrap(db), routeMessage); !worked || err != nil {
		t.Fatal(worked, err)
	}
	check(wire, "delivered", 1, len(want))
	post(wire)
	if worked, err := router.ProcessOne(ctx, pg.Wrap(db), routeMessage); worked || err != nil {
		t.Fatal(worked, err)
	}
	// A delivered ticket owns its files even after receipt retention expires.
	if n, err := Purge(ctx, pg.Wrap(db), time.Now().Add(time.Hour)); err != nil || n != int64(len(rejected))+1 {
		t.Fatal(n, err)
	}
	checkParts(db)
}

func TestTicketImages(t *testing.T) {
	t.Parallel()
	db, ids := assignedTickets(t)
	for i, ticket := range ids {
		parts, err := readTicket(deskMessage(t, i+1))
		if err != nil || len(parts) != 5 {
			t.Fatal(len(parts), err)
		}
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		req.SetPathValue("ticket", fmt.Sprint(ticket))
		w := httptest.NewRecorder()
		ticketDesk(t, db, int64(i+1))(w, req)
		want := fmt.Sprintf(`<!doctype html><meta charset=utf-8><main>Tea &amp; 茶 &lt;img src=/track&gt;<br><img src="/tickets/%d/images/photo@shop.test" alt=""></main>`, ticket)
		if w.Code != 200 || w.Body.String() != want {
			t.Fatalf("ticket page %d: %s", w.Code, w.Body.String())
		}
		for _, ref := range []string{"cid:photo@shop.test", "cid:", "cid:download@shop.test", "cid:missing@shop.test", "https://shop.test/photo"} {
			for agent := range int64(4) {
				got, err := ticketImage(t.Context(), db, agent, ticket, ref)
				if agent == int64(i+1) && ref == "cid:photo@shop.test" {
					if err != nil || !bytes.Equal(got, parts[2].Data) {
						t.Fatal("wrong image", err)
					}
				} else if !errors.Is(err, pgx.ErrNoRows) {
					t.Fatal(agent, ticket, ref, err)
				}
			}
		}
	}
}
