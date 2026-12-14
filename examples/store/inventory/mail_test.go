package inventory

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"grail/internal/testdb"
	"grail/job"
	"grail/mailbox"
	"grail/record"
)

// D20 trial. A local provider accepts message/rfc822 over HTTP. The
// subscription is resolved again on each attempt, before any network I/O.
func TestRestockMail(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	_, err := db.Exec(ctx, `CREATE TABLE receipts(message_id text, checksum bytea, PRIMARY KEY(message_id,checksum))`)
	if err != nil {
		t.Fatal(err)
	}
	const recipient = "ada@example.org"
	const name = "Café 茶"
	enqueue := func() string {
		t.Helper()
		p, err := (ProductInput{Name: name}).Save(ctx, db, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := Subscribe(ctx, db, p.ID, recipient); err != nil {
			t.Fatal(err)
		}
		sub, err := Products.Subscribers.For(p).First(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := (ProductInput{Name: name, InventoryCount: 1}).Save(ctx, db, p.ID); err != nil {
			t.Fatal(err)
		}
		return sub.Token
	}
	var attempts atomic.Int32
	bodies := make(chan string, 3)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Content-Type") != "message/rfc822" {
			w.WriteHeader(400)
			return
		}
		msg, err := mail.ReadMessage(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
		if err != nil || subject != name+" is back in stock" || msg.Header.Get("To") != recipient || msg.Header.Get("Content-Transfer-Encoding") != "quoted-printable" || msg.Header.Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Errorf("unexpected headers %v: %v", msg.Header, err)
		}
		body, err := io.ReadAll(quotedprintable.NewReader(msg.Body))
		if err != nil {
			t.Error(err)
		}
		bodies <- string(body)
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer provider.Close()

	runner := job.Runner[restock]{Queue: restocks, Rules: []job.Rule[restock]{
		{Discard: true, Match: func(err error) bool { return errors.Is(err, job.ErrRecordNotFound) }},
		{Name: "provider", Attempts: 2, Wait: job.Fixed(0, 0), Match: func(err error) bool { return errors.Is(err, errMailUnavailable) }},
	}}
	deliver := func(ctx context.Context, id int64, e restock) error {
		if err := e.resolve(ctx, db); err != nil {
			return err
		}
		return sendRestock(ctx, provider, id, e.message())
	}
	work := func(want bool, cause error) {
		t.Helper()
		worked, err := runner.PerformOne(ctx, db, deliver)
		if worked != want || !errors.Is(err, cause) {
			t.Fatalf("worked %v error %v", worked, err)
		}
	}
	checkBody := func(token string) {
		t.Helper()
		select {
		case body := <-bodies:
			if !strings.HasSuffix(body, "\r\nUnsubscribe: /unsubscribe/"+token) {
				t.Fatal(body)
			}
		default:
			t.Fatal("missing MIME delivery")
		}
	}
	first := enqueue()
	work(true, errMailUnavailable)
	checkBody(first)
	// Same Message-ID with different source bytes is a separate delivery.
	inbound := func(token string) string {
		return "Message-ID: <reply@example.org>\r\nTo: stop+" + token + "@example.org\r\n\r\nstop"
	}
	// Rollback must release both the subscription and the duplicate marker.
	abort := errors.New("abort delivery")
	err = record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		applied, err := routeStop(ctx, tx, inbound(first))
		if err != nil || !applied {
			return fmt.Errorf("first delivery %v: %w", applied, err)
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	type result struct {
		applied bool
		err     error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			applied, err := routeStop(ctx, db, inbound(first))
			results <- result{applied, err}
		}()
	}
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.applied == b.applied {
		t.Fatalf("duplicate results %+v %+v", a, b)
	}
	work(true, nil)
	work(false, nil)
	if attempts.Load() != 1 {
		t.Fatal("retried delivery after unsubscribe")
	}
	second := enqueue()
	work(true, nil)
	checkBody(second)
	if attempts.Load() != 2 {
		t.Fatal("expected one accepted delivery")
	}
	if applied, err := routeStop(ctx, db, inbound(second)); err != nil || !applied {
		t.Fatal(applied, err)
	}
}

func routeStop(ctx context.Context, db record.DB, raw string) (bool, error) {
	msg, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		return false, err
	}
	to, err := msg.Header.AddressList("To")
	if err != nil || len(to) != 1 {
		return false, errors.New("expected one recipient")
	}
	local, domain, _ := strings.Cut(to[0].Address, "@")
	token, ok := strings.CutPrefix(local, "stop+")
	if !ok || domain != "example.org" || token == "" {
		return false, errors.New("unroutable")
	}
	sum := sha256.Sum256([]byte(raw))
	return record.Transaction(ctx, db, func(tx pgx.Tx) (bool, error) {
		tag, err := tx.Exec(ctx, `INSERT INTO receipts VALUES($1,$2) ON CONFLICT DO NOTHING`, msg.Header.Get("Message-ID"), sum[:])
		if err != nil || tag.RowsAffected() == 0 {
			return false, err
		}
		n, err := Subscribers.Where(Subscribers.Token.Eq(token)).DeleteAll(ctx, tx)
		if err == nil && n != 1 {
			return false, errors.New("subscription missing")
		}
		return n == 1, err
	})
}

var errMailUnavailable = errors.New("provider unavailable")

func sendRestock(ctx context.Context, provider *httptest.Server, id int64, m mailbox.Message) error {
	var wire strings.Builder
	fmt.Fprintf(&wire, "From: alerts@example.org\r\nTo: %s\r\nSubject: %s\r\n"+
		"Message-ID: <restock-%d@example.org>\r\nMIME-Version: 1.0\r\n"+
		"Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", m.Recipient, mime.QEncoding.Encode("UTF-8", m.Subject), id)
	enc := quotedprintable.NewWriter(&wire)
	if _, err := io.WriteString(enc, m.Body); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", provider.URL, strings.NewReader(wire.String()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "message/rfc822")
	res, err := provider.Client().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusServiceUnavailable {
		return errMailUnavailable
	}
	if res.StatusCode != http.StatusAccepted {
		return errors.New(res.Status)
	}
	return nil
}
