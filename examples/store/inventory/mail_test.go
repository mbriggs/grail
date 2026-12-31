package inventory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/job/jobtest"
	"github.com/mbriggs/grail/mailbox"
	"github.com/mbriggs/grail/mailer"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/pg"
)

func enqueueRestockMail(t *testing.T, db record.DB, name, recipient string) Subscriber {
	ctx := t.Context()
	t.Helper()
	p, err := (ProductInput{Name: name}).Save(ctx, db, 0)
	if err != nil {
		t.Fatal(err)
	}
	if subscribeErr := Subscribe(ctx, db, p.ID, recipient); subscribeErr != nil {
		t.Fatal(subscribeErr)
	}
	sub, err := Products.Subscribers.For(&p).First(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (ProductInput{Name: name, InventoryCount: 1}).Save(ctx, db, p.ID); err != nil {
		t.Fatal(err)
	}
	return *sub
}

// A local provider accepts message/rfc822 over HTTPS. The
// subscription is resolved again on each attempt, before any network I/O.
func TestRestockMail(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	records := pg.Wrap(db)
	const recipient = "ada@example.org"
	const name = "Café 茶 & O'Brien <Tea>"
	var attempts atomic.Int32
	type delivery struct{ id, plain, html string }
	bodies := make(chan delivery, 3)
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer local" || r.Header.Get("Content-Type") != "message/rfc822" {
			w.WriteHeader(400)
			return
		}
		msg, err := mail.ReadMessage(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if link := msg.Header.Get("List-Unsubscribe"); link != "<mailto:"+msg.Header.Get("Reply-To")+">" || msg.Header.Get("List-Unsubscribe-Post") != "" {
			t.Error("unsubscribe header does not use the reply mailbox")
		}
		subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
		if err != nil || subject != name+" is back in stock" || msg.Header.Get("To") != recipient {
			t.Errorf("unexpected headers %v: %v", msg.Header, err)
		}
		plain, html, err := alternatives(msg)
		if err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		bodies <- delivery{msg.Header.Get("Message-ID"), plain, html}
		if attempts.Add(1) <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer provider.Close()
	m, err := (RestockMailer{From: "alerts@example.org", Origin: "https://store.example.org"}).WithProvider(provider.URL, "local", provider.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := m.Preview()
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(preview))
	if err != nil {
		t.Fatal(err)
	}
	plain, html, err := alternatives(msg)
	if err != nil || !strings.Contains(plain, "https://store.example.org/unsubscribe/preview") || !strings.Contains(html, "Tea &amp; coffee") || attempts.Load() != 0 {
		t.Fatal(plain, html, err)
	}
	work := func(want bool, cause error) {
		t.Helper()
		worked, deliverOneErr := pollRestock(ctx, records, m)
		if worked != want || !errors.Is(deliverOneErr, cause) {
			t.Fatalf("worked %v error %v", worked, deliverOneErr)
		}
	}
	checkBody := func(token string) delivery {
		t.Helper()
		select {
		case body := <-bodies:
			stop := m.Origin + "/unsubscribe/" + token
			if body.id == "" || !strings.HasPrefix(body.plain, name+" is back in stock.\r\n") || !strings.HasSuffix(body.plain, "\r\nUnsubscribe: "+stop) || !strings.Contains(body.html, `href="`+stop+`"`) || !strings.Contains(body.html, "Café 茶 &amp; O&#39;Brien &lt;Tea&gt;") {
				t.Fatal(body)
			}
			return body
		default:
			t.Fatal("missing MIME delivery")
			return delivery{}
		}
	}
	first := enqueueRestockMail(t, records, name, recipient).Token
	work(true, ErrMailUnavailable)
	initial := checkBody(first)
	// Same Message-ID with different source bytes is a separate delivery.
	inbound := func(token string) string {
		return "Message-ID: <reply@example.org>\r\nTo: stop+" + token + "@example.org\r\n\r\nstop"
	}
	// Rollback must release both the job and the duplicate marker.
	abort := errors.New("abort delivery")
	err = records.Transaction(ctx, func(tx record.Tx) error {
		applied, receiveErr := mailbox.Receive(ctx, tx, []byte(inbound(first)))
		if receiveErr != nil || !applied {
			return fmt.Errorf("first delivery %v: %w", applied, receiveErr)
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	type result struct {
		err     error
		applied bool
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			applied, receiveErr := mailbox.Receive(ctx, records, []byte(inbound(first)))
			results <- result{applied: applied, err: receiveErr}
		}()
	}
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.applied == b.applied {
		t.Fatalf("duplicate results %+v %+v", a, b)
	}
	// A handler failure must restore the subscriber, then retry the same receipt.
	router := mailbox.Router{Attempts: 2, Wait: job.Fixed(time.Hour, 0)}
	worked, err := router.ProcessOne(ctx, records, func(ctx context.Context, tx record.Tx, msg *mail.Message) error {
		if routeStopErr := m.routeStop(ctx, tx, msg); routeStopErr != nil {
			return routeStopErr
		}
		return abort
	})
	if !worked || !errors.Is(err, abort) {
		t.Fatal(worked, err)
	}
	if worked, processOneErr := router.ProcessOne(ctx, records, m.routeStop); worked || processOneErr != nil {
		t.Fatal("early delivery", worked, processOneErr)
	}
	if exists, existsErr := Subscribers.Where(Subscribers.Token.Eq(first)).Exists(ctx, records); existsErr != nil || !exists {
		t.Fatal("subscription lost during retry", exists, existsErr)
	}
	// Advance only the delayed reply. The failed outbound delivery is also pending.
	tag, err := db.Exec(ctx, `UPDATE grail_jobs.pending SET available_at=clock_timestamp()
 WHERE queue='grail.mailbox.route' AND available_at > clock_timestamp() + interval '59 minutes'`)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatal("missing delayed reply", tag, err)
	}
	routeReply := func(delivered, bounced int) {
		t.Helper()
		if worked, err := router.ProcessOne(ctx, records, m.routeStop); !worked || err != nil {
			t.Fatal(worked, err)
		}
		if worked, err := router.ProcessOne(ctx, records, m.routeStop); worked || err != nil {
			t.Fatal(worked, err)
		}
		var good, rejected int
		err := db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status='delivered'),
			count(*) FILTER (WHERE status='bounced') FROM grail_mailbox.inbound_emails`).Scan(&good, &rejected)
		if err != nil || good != delivered || rejected != bounced {
			t.Fatal(good, rejected, err)
		}
	}
	routeReply(1, 0)
	work(true, nil)
	work(false, nil)
	if attempts.Load() != 1 {
		t.Fatal("retried delivery after unsubscribe")
	}
	sub := enqueueRestockMail(t, records, name, recipient)
	productID, second := sub.ProductID, sub.Token
	work(true, ErrMailUnavailable)
	retry := checkBody(second)
	work(true, nil)
	if got := checkBody(second); got != retry || got.id == initial.id {
		t.Fatal("unstable delivery identity", got, retry)
	}
	if attempts.Load() != 3 {
		t.Fatal("expected one accepted delivery")
	}
	relay := httptest.NewTLSServer(mailbox.Relay{DB: records, Password: "local", MaxBytes: 4096})
	defer relay.Close()
	postReply := func(raw string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, relay.URL, strings.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("actionmailbox", "local")
		req.Header.Set("Content-Type", "message/rfc822")
		resp, err := relay.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		if resp.StatusCode != http.StatusNoContent {
			t.Fatal(resp.Status)
		}
	}
	// A valid token in forwarding metadata alone must never cancel a subscription.
	postReply(strings.Replace(inbound(second), "To: ", "X-Forwarded-To: ", 1))
	routeReply(1, 1)
	if exists, err := Subscribers.Where(Subscribers.Token.Eq(second)).Exists(ctx, records); err != nil || !exists {
		t.Fatal("forwarded reply changed subscription", err)
	}
	postReply(inbound(second))
	postReply(inbound(second))
	routeReply(2, 1)
	if exists, err := Subscribers.Where(Subscribers.Token.Eq(second)).Exists(ctx, records); err != nil || exists {
		t.Fatal(exists, err)
	}

	// Retention ends deduplication. A late replay must not unsubscribe a
	// fresh subscription for the same product and address.
	if _, ok, err := ReserveStock(ctx, records, productID, 1); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := Subscribe(ctx, records, productID, recipient); err != nil {
		t.Fatal(err)
	}
	if n, err := mailbox.Purge(ctx, records, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	postReply(inbound(second))
	postReply(inbound(second))
	routeReply(0, 1)
	if current, err := Subscribers.Sole(ctx, records); err != nil || current.ProductID != productID || current.Email != recipient || current.Token == second {
		t.Fatal(current.ID, err)
	}
}

func alternatives(msg *mail.Message) (string, string, error) {
	kind, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || kind != "multipart/alternative" {
		return "", "", errors.New("expected multipart alternatives")
	}
	parts := multipart.NewReader(msg.Body, params["boundary"])
	var bodies []string
	for _, format := range []string{"text/plain", "text/html"} {
		p, err := parts.NextPart()
		if err != nil {
			return "", "", err
		}
		if p.Header.Get("Content-Type") != format+"; charset=utf-8" {
			return "", "", errors.New("unexpected part type")
		}
		b, err := io.ReadAll(p)
		if err != nil {
			return "", "", err
		}
		bodies = append(bodies, string(b))
	}
	if _, err := parts.NextPart(); err != io.EOF {
		return "", "", errors.New("unexpected extra part")
	}
	return bodies[0], bodies[1], nil
}

// The worker loses the same COMMIT reply whether PostgreSQL kept the unsubscribe
// or a constraint turned it into a retry. Only committed state can guide recovery.
func TestUnsubscribeCommitReply(t *testing.T) {
	for _, outcome := range []string{"committed", "rejected"} {
		t.Run(outcome, func(t *testing.T) {
			t.Parallel()
			ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
			records := pg.Wrap(db)
			sub := enqueueRestockMail(t, records, "Tea", "ada@example.org")
			raw := []byte("To: stop+" + sub.Token + "@example.org\r\n\r\nstop")
			if fresh, err := mailbox.Receive(ctx, records, raw); err != nil || !fresh {
				t.Fatal(fresh, err)
			}
			rejected := outcome == "rejected"
			if rejected {
				// The deletion only fails once the handler has returned.
				if _, err := db.Exec(ctx, `CREATE TABLE hold(subscriber_id bigint REFERENCES subscribers DEFERRABLE INITIALLY DEFERRED);
 INSERT INTO hold SELECT id FROM subscribers`); err != nil {
					t.Fatal(err)
				}
			}
			cfg := db.Config().ConnConfig
			// The first commit is the claim's.
			fault := &testdb.CommandFault{Prefix: "commit", Drop: testdb.DropNextReply(cfg), SkipFirst: true}
			cfg.Tracer = fault
			conn, err := pgx.ConnectConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer testcases.CloseContext(t, conn)
			router := mailbox.Router{}
			worked, err := router.ProcessOne(ctx, pg.Wrap(conn), (RestockMailer{}).routeStop)
			fault.Check(t)
			if !worked || err == nil {
				t.Fatalf("uncertain commit worked=%t err=%v", worked, err)
			}
			checkState := func(pending bool) {
				t.Helper()
				var status string
				var subscribed bool
				var queued int
				err := db.QueryRow(ctx, `SELECT status,
 EXISTS(SELECT FROM subscribers WHERE token=$1),
 (SELECT count(*) FROM grail_jobs.pending WHERE queue='grail.mailbox.route' AND payload=to_jsonb(r.id))
 FROM grail_mailbox.inbound_emails r WHERE source=$2`, sub.Token, raw).Scan(&status, &subscribed, &queued)
				want, jobs := "delivered", 0
				if pending {
					want, jobs = "pending", 1
				}
				if err != nil || status != want || subscribed != pending || queued != jobs {
					t.Fatalf("status=%s subscribed=%t queued=%d want %s: %v", status, subscribed, queued, want, err)
				}
			}
			checkState(rejected)
			future := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
			if fresh, err := mailbox.Receive(ctx, records, raw); err != nil || fresh {
				t.Fatal(fresh, err)
			}
			if rejected {
				if n, err := mailbox.Purge(ctx, records, future); err != nil || n != 0 {
					t.Fatal("pending receipt purged", n, err)
				}
				if _, err := db.Exec(ctx, "DROP TABLE hold; UPDATE grail_jobs.pending SET available_at=now()"); err != nil {
					t.Fatal(err)
				}
			}
			if worked, err := router.ProcessOne(ctx, records, (RestockMailer{}).routeStop); worked != rejected || err != nil {
				t.Fatal(worked, err)
			}
			checkState(false)
			if n, err := mailbox.Purge(ctx, records, future); err != nil || n != 1 {
				t.Fatal("delivered receipt retained", n, err)
			}
		})
	}
}

// The provider has accepted the message before the worker tries to delete
// the job. A failed acknowledgement cannot undo that external effect.
func TestRestockAcknowledgement(t *testing.T) {
	for _, scenario := range []string{"reply lost", "cancel", "refuse", "refuse then resubscribe"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			db := testdb.Postgres(t, os.DirFS("../db/migrate"))
			records := pg.Wrap(db)
			sub := enqueueRestockMail(t, records, "Tea", "ada@example.org")
			cfg := db.Config()
			cfg.MaxConns = 1
			// Send DELETE in one round trip so the dropped reply belongs to
			// execution, never to statement preparation.
			cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
			fault := &testdb.CommandFault{Prefix: "delete from grail_jobs.pending"}
			refuse := strings.HasPrefix(scenario, "refuse")
			if scenario == "reply lost" {
				fault.Drop = testdb.DropNextReply(cfg.ConnConfig)
			}
			if refuse {
				// A save that can't work leaves the job as a killed worker does.
				_, err := db.Exec(ctx, `CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'refused' USING ERRCODE='23514'; END $$;
CREATE TRIGGER refuse BEFORE DELETE ON grail_jobs.pending FOR EACH ROW EXECUTE FUNCTION refuse()`)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				cfg.ConnConfig.Tracer = fault
			}
			worker, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer worker.Close()

			var accepted []string
			m := RestockMailer{Origin: "https://store.example.org", From: "alerts@example.org"}
			m.Send = func(_ context.Context, wire []byte) error {
				msg, readMessageErr := mail.ReadMessage(bytes.NewReader(wire))
				if readMessageErr != nil {
					return readMessageErr
				}
				accepted = append(accepted, msg.Header.Get("Message-ID"))
				return nil
			}
			worked, err := pollRestock(ctx, pg.Wrap(worker), m)
			if refuse {
				if _, dropErr := db.Exec(ctx, "DROP TRIGGER refuse ON grail_jobs.pending"); dropErr != nil {
					t.Fatal(dropErr)
				}
			} else {
				fault.Check(t)
			}
			// One cancelled save is tried again, so that job is done.
			if !worked || (err == nil) != (scenario == "cancel") || len(accepted) != 1 || accepted[0] == "" {
				t.Fatal(worked, err, accepted)
			}
			if worked, deliverOneErr := pollRestock(ctx, records, m); worked || deliverOneErr != nil {
				t.Fatal("early retry", worked, deliverOneErr)
			}

			// Advance only the original lease. The accepted DELETE left no job.
			var claimed int64
			if err := db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending WHERE queue=$1 AND claim_token IS NOT NULL AND attempts=1", string(restocks)).Scan(&claimed); err != nil {
				t.Fatal(err)
			}
			expired := jobtest.ExpireLeases(t, records, restocks)
			retry := refuse
			if (expired == 1) != retry || claimed != expired {
				t.Fatalf("%d abandoned leases, %d after one attempt", expired, claimed)
			}
			if scenario == "refuse then resubscribe" {
				if _, err := Subscribers.Destroy(ctx, records, sub.ID); err != nil {
					t.Fatal(err)
				}
				if _, ok, err := ReserveStock(ctx, records, sub.ProductID, 1); err != nil || !ok {
					t.Fatal(ok, err)
				}
				if err := Subscribe(ctx, records, sub.ProductID, sub.Email); err != nil {
					t.Fatal(err)
				}
			}
			if worked, err := pollRestock(ctx, records, m); worked != retry || err != nil {
				t.Fatal("retry", worked, err)
			}
			// The job may run again, but the message isn't sent again.
			if len(accepted) != 1 {
				t.Fatal(accepted)
			}
			var pending int
			if err := db.QueryRow(ctx, "SELECT count(*) FROM grail_jobs.pending WHERE queue=$1", string(restocks)).Scan(&pending); err != nil || pending != 0 {
				t.Fatal(pending, err)
			}
		})
	}
}

func TestRailsRestockPreview(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	m := RestockMailer{From: "alerts@example.org", Origin: "https://store.example.org"}
	preview, err := m.Sample(templates)
	if err != nil {
		t.Fatal(err)
	}
	preview.From.Name = "Tea, Inc."
	preview.To[0].Name = "Renée"
	preview.ReplyTo.Address = "returns@example.org"
	preview.ReplyTo.Name = "Returns"
	plain, err := preview.Encode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 256)
	for i := range data {
		data[i] = byte(i)
	}
	preview.Attachments = []mailer.Attachment{
		{Name: "stock.bin", Type: "application/octet-stream", Data: data},
		{Name: "empty.bin", Type: "application/octet-stream"},
		{Name: "résumé + 茶.csv", Type: "text/csv", Data: []byte("Tea,3\r\n")},
		{Name: "meeting.ics", Type: "text/calendar; method=REQUEST", Data: []byte("BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n")},
	}
	mixed, err := preview.Encode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	preview.Subject = "=?UTF-8?B?VGVh?= is back in stock"
	preview.Attachments = []mailer.Attachment{
		{Name: `Tea "large" + 50%.bin`, Type: "application/octet-stream", Data: data},
	}
	literal, err := preview.Encode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	wires := [][]byte{plain, mixed, literal}
	files := fstest.MapFS{"notice.text.grail": {Data: []byte("Tea")}, "notice.html.grail": {Data: []byte(`<img src="{{ data.URL() }}">`)}}
	views, err := mailer.LoadViews[struct{}, mailer.Attachment](files, "notice")
	if err != nil {
		t.Fatal(err)
	}
	image := mailer.Inline("badge.png", "image/png", []byte{0, 1, 255})
	for _, download := range []bool{false, true} {
		preview.Attachments = []mailer.Attachment{image}
		if download {
			preview.Attachments = append(preview.Attachments, mailer.Attachment{Name: "stock.bin", Type: "application/octet-stream", Data: data})
		}
		msg, err := views.Render(struct{}{}, image, preview)
		if err != nil {
			t.Fatal(err)
		}
		wire, err := msg.Encode(time.Now())
		if err != nil {
			t.Fatal(err)
		}
		wires = append(wires, wire)
	}
	// The same file set can also bind one explicit alternative.
	files["notice.text.grail"].Data = []byte("{{ data }}")
	files["notice.html.grail"].Data = []byte("<b>{{ data }}</b>")
	for index, name := range []string{"notice.text.grail", "notice.html.grail", "notice.html.grail"} {
		single, err := mailer.LoadViews[struct{}, string](files, name)
		if err != nil {
			t.Fatal(err)
		}
		preview.Attachments = nil
		if index == 2 {
			preview.Attachments = []mailer.Attachment{{Name: "stock.bin", Type: "application/octet-stream", Data: data}}
		}
		msg, err := single.Render(struct{}{}, "Tea & cake", preview)
		if err != nil {
			t.Fatal(err)
		}
		wire, err := msg.Encode(time.Now())
		if err != nil {
			t.Fatal(err)
		}
		wires = append(wires, wire)
	}
	var input bytes.Buffer
	if err := json.NewEncoder(&input).Encode(wires); err != nil {
		t.Fatal(err)
	}
	var args []string
	for _, pkg := range []string{"actionmailer", "activesupport", "actionview", "actionpack", "activejob", "activemodel"} {
		args = append(args, "-I"+filepath.Join(root, pkg, "lib"))
	}
	cmd := testcases.Ruby(t.Context(), append(args, "testdata/preview.rb")...)
	cmd.Stdin = &input
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func TestRestockSubjectFallback(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	records := pg.Wrap(db)
	for i, name := range []string{"Tea\r\nGreen", strings.Repeat("茶", 120)} {
		input := ProductInput{Name: name}
		p, err := input.Save(ctx, records, 0)
		if err != nil {
			t.Fatal(err)
		}
		// Each worker claims one notification from the same restock.
		for _, email := range []string{"ada@example.org", "grace@example.org"} {
			if subscribeErr := Subscribe(ctx, records, p.ID, email); subscribeErr != nil {
				t.Fatal(subscribeErr)
			}
		}
		input.InventoryCount = 1
		if _, saveErr := input.Save(ctx, records, p.ID); saveErr != nil {
			t.Fatal(saveErr)
		}
		var wire []byte
		m := RestockMailer{From: "alerts@example.org", Origin: "https://store.example.org", Send: func(_ context.Context, data []byte) error {
			wire = data
			return nil
		}}
		if worked, deliverOneErr := pollRestock(ctx, records, m); deliverOneErr != nil || !worked {
			t.Fatalf("delivery worked=%v err=%v", worked, deliverOneErr)
		}
		msg, err := mail.ReadMessage(bytes.NewReader(wire))
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("Product #%d is back in stock", p.ID)
		if got := msg.Header.Get("Subject"); got != want {
			t.Fatal(got)
		}
		_, html, err := alternatives(msg)
		if err != nil || !strings.Contains(html, name) {
			t.Fatal(html, err)
		}
		if worked, deliverRestockErr := pollRestock(ctx, records, RestockMailer{}); deliverRestockErr != nil || !worked {
			t.Fatalf("capture worked=%v err=%v", worked, deliverRestockErr)
		}
		captured, err := deliveries.All(ctx, records)
		if err != nil || len(captured) != i+1 || captured[i].Subject != want {
			t.Fatal(captured, err)
		}
	}
}

func TestRestockDisplaySender(t *testing.T) {
	m := RestockMailer{Origin: "https://store.example.org", From: "Stockroom <alerts@shop.example>"}
	msg, err := m.Sample(templates)
	if err != nil || msg.From.Name != "Stockroom" || msg.ID != "preview@shop.example" || msg.ReplyTo.Address != "stop+preview@shop.example" {
		t.Fatal(msg, err)
	}
	if len(msg.Headers) != 1 || msg.Headers[0] != (mailer.Header{Name: "List-Unsubscribe", Value: "<mailto:stop+preview@shop.example>"}) {
		t.Fatal(msg.Headers)
	}
	if _, err := msg.Encode(time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestMailConfiguration(t *testing.T) {
	var m RestockMailer
	if worked, err := pollRestock(t.Context(), nil, m); worked || err == nil {
		t.Fatal("missing database consumed work")
	}
	for _, origin := range []string{"", "http://store.example.org", "https://user@store.example.org", "https://store.example.org/shop", "https://store.example.org?test", "https://store.example.org/#test"} {
		m.Origin = origin
		m.From = "alerts@example.org"
		if wire, err := m.Preview(); err == nil || wire != nil {
			t.Fatalf("accepted origin %q", origin)
		}
	}
}

func BenchmarkRestockPreview(b *testing.B) {
	m := RestockMailer{From: "alerts@example.org", Origin: "https://store.example.org"}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := m.Preview(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestUnsubscribeAddress(t *testing.T) {
	t.Parallel()
	const stop = "stop+token@example.org"
	for _, header := range []string{"To: " + stop + ", x@example.org", "To: " + stop + "\r\nTo: x@example.org", "To: stop+token@example.net", "To: stop+@example.org", "Cc: " + stop, "Bcc: " + stop, "X-Original-To: " + stop, "X-Forwarded-To: " + stop} {
		msg, err := mail.ReadMessage(strings.NewReader(header + "\r\n\r\n"))
		if err != nil {
			t.Fatal(err)
		}
		if err := (RestockMailer{}).routeStop(t.Context(), nil, msg); !errors.Is(err, mailbox.ErrBounce) {
			t.Errorf("%s: %v", header, err)
		}
	}
}

func TestMailProvider(t *testing.T) {
	t.Parallel()
	m := RestockMailer{Origin: "https://store.example.org", From: "alerts@example.org"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var followed atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cancel":
			_, _ = io.Copy(io.Discard, r.Body)
			cancel()
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
				t.Error("provider did not see cancellation")
			}
		case "/redirect":
			http.Redirect(w, r, "/leak", http.StatusTemporaryRedirect)
		case "/leak":
			followed.Store(true)
			w.WriteHeader(http.StatusAccepted)
		default:
			http.Error(w, "private diagnostics", http.StatusForbidden)
		}
	}))
	defer server.Close()
	for _, tc := range []struct{ url, token string }{
		{"http://example.org", "private"}, {"https://private@example.org", "private"},
		{server.URL + "#private", "private"}, {server.URL, ""}, {server.URL, "private\r\nheader"},
	} {
		if _, err := m.WithProvider(tc.url, tc.token, nil); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("accepted malformed settings or leaked token")
		}
	}
	invalid := m
	invalid.From = "private"
	if _, err := invalid.WithProvider(server.URL, "private", nil); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("invalid sender")
	}
	for _, path := range []string{"/redirect", "/reject", "/cancel"} {
		configured, err := m.WithProvider(server.URL+path, "private", server.Client().Transport)
		if err != nil {
			t.Fatal(err)
		}
		err = configured.Send(ctx, []byte("private payload"))
		if err == nil || strings.Contains(err.Error(), "private") || followed.Load() || errors.Is(err, context.Canceled) != (path == "/cancel") {
			t.Fatalf("unexpected %s result: %v", path, err)
		}
	}
}

func pollRestock(ctx context.Context, db record.DB, m RestockMailer) (bool, error) {
	poll, err := m.RestockHandler(db).Poll(db)
	if err != nil {
		return false, err
	}
	return poll(ctx)
}

// The provider takes so many letters at a time, however many readers wait for the product.
func TestRestockMailRate(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := testdb.Postgres(t, os.DirFS("../db/migrate"))
	records := pg.Wrap(db)
	enqueueRestockMail(t, records, "Tea", "reader@example.org")
	sent := 0
	m := RestockMailer{Origin: "https://store.example.org", From: "alerts@example.org", Send: func(context.Context, []byte) error { sent++; return nil }}
	if err := restockMail.TakeN(ctx, records, restockMail.Max); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if worked, err := pollRestock(ctx, records, m); !worked || err != nil || sent != 0 {
			t.Fatal(worked, err, sent)
		}
		if n := jobtest.MakeDue(t, records, restocks); n != 1 {
			t.Fatalf("%d letters wait", n)
		}
	}
	jobtest.Refill(t, records, restockMail)
	if worked, err := pollRestock(ctx, records, m); !worked || err != nil || sent != 1 {
		t.Fatal(worked, err, sent)
	}
}
