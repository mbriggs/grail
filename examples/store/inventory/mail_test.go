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
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"grail/internal/mailbox"
	"grail/internal/outbound"
	"grail/internal/testdb"
	"grail/mailer"
	"grail/record"
)

// D20 trial. A local provider accepts message/rfc822 over HTTP. The
// subscription is resolved again on each attempt, before any network I/O.
func TestRestockMail(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	_, err := db.Exec(ctx, mailbox.Schema)
	if err != nil {
		t.Fatal(err)
	}
	const recipient = "ada@example.org"
	const name = "Café 茶 <Tea>"
	enqueue := func() (int64, string) {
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
		return p.ID, sub.Token
	}
	var attempts atomic.Int32
	type delivery struct{ id, plain, html string }
	bodies := make(chan delivery, 3)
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
	m := RestockMailer{From: "alerts@example.org", Origin: "https://store.example.org", Send: func(ctx context.Context, wire []byte) error { return sendRestock(ctx, provider, wire) }}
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
		worked, err := m.DeliverOne(ctx, db)
		if worked != want || !errors.Is(err, cause) {
			t.Fatalf("worked %v error %v", worked, err)
		}
	}
	checkBody := func(token string) delivery {
		t.Helper()
		select {
		case body := <-bodies:
			stop := m.Origin + "/unsubscribe/" + token
			if body.id == "" || !strings.HasSuffix(body.plain, "\r\nUnsubscribe: "+stop) || !strings.Contains(body.html, `href="`+stop+`"`) || !strings.Contains(body.html, "Café 茶 &lt;Tea&gt;") {
				t.Fatal(body)
			}
			return body
		default:
			t.Fatal("missing MIME delivery")
			return delivery{}
		}
	}
	_, first := enqueue()
	work(true, ErrMailUnavailable)
	initial := checkBody(first)
	// Same Message-ID with different source bytes is a separate delivery.
	inbound := func(token string) string {
		return "Message-ID: <reply@example.org>\r\nTo: stop+" + token + "@example.org\r\n\r\nstop"
	}
	// Rollback must release both the job and the duplicate marker.
	abort := errors.New("abort delivery")
	err = record.TransactionFunc(ctx, db, func(tx pgx.Tx) error {
		applied, err := mailbox.Receive(ctx, tx, []byte(inbound(first)))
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
			applied, err := mailbox.Receive(ctx, db, []byte(inbound(first)))
			results <- result{applied, err}
		}()
	}
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.applied == b.applied {
		t.Fatalf("duplicate results %+v %+v", a, b)
	}
	// A handler failure must restore the subscriber, then retry the same receipt.
	worked, err := mailbox.ProcessOne(ctx, db, func(ctx context.Context, tx pgx.Tx, msg *mail.Message) error {
		if err := routeStop(ctx, tx, msg); err != nil {
			return err
		}
		return abort
	})
	if !worked || !errors.Is(err, abort) {
		t.Fatal(worked, err)
	}
	routeReply := func(delivered, bounced int) {
		t.Helper()
		if worked, err := mailbox.ProcessOne(ctx, db, routeStop); !worked || err != nil {
			t.Fatal(worked, err)
		}
		if worked, err := mailbox.ProcessOne(ctx, db, routeStop); worked || err != nil {
			t.Fatal(worked, err)
		}
		var good, rejected int
		err := db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status='delivered'),
			count(*) FILTER (WHERE status='bounced') FROM inbound_emails`).Scan(&good, &rejected)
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
	productID, second := enqueue()
	work(true, ErrMailUnavailable)
	retry := checkBody(second)
	work(true, nil)
	if got := checkBody(second); got != retry || got.id == initial.id {
		t.Fatal("unstable delivery identity", got, retry)
	}
	if attempts.Load() != 3 {
		t.Fatal("expected one accepted delivery")
	}
	relay := httptest.NewTLSServer(mailbox.Relay{DB: db, Password: "local", MaxBytes: 4096})
	defer relay.Close()
	postReply := func() {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, relay.URL, strings.NewReader(inbound(second)))
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("actionmailbox", "local")
		req.Header.Set("Content-Type", "message/rfc822")
		resp, err := relay.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatal(resp.Status)
		}
	}
	postReply()
	postReply()
	routeReply(2, 0)
	if exists, err := Subscribers.Where(Subscribers.Token.Eq(second)).Exists(ctx, db); err != nil || exists {
		t.Fatal(exists, err)
	}

	// Retention ends deduplication. A late replay must not unsubscribe a
	// fresh subscription for the same product and address.
	if _, ok, err := ReserveStock(ctx, db, productID, 1); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := Subscribe(ctx, db, productID, recipient); err != nil {
		t.Fatal(err)
	}
	if n, err := mailbox.Purge(ctx, db, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	postReply()
	postReply()
	routeReply(0, 1)
	if current, err := Subscribers.Sole(ctx, db); err != nil || current.ProductID != productID || current.Email != recipient || current.Token == second {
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

func sendRestock(ctx context.Context, provider *httptest.Server, wire []byte) error {
	req, err := http.NewRequestWithContext(ctx, "POST", provider.URL, bytes.NewReader(wire))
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
		return ErrMailUnavailable
	}
	if res.StatusCode != http.StatusAccepted {
		return errors.New(res.Status)
	}
	return nil
}

func TestRailsRestockPreview(t *testing.T) {
	root := os.Getenv("GRAIL_RAILS_ROOT")
	if root == "" {
		t.Skip("set GRAIL_RAILS_ROOT for the Action Mailer comparison")
	}
	m := RestockMailer{From: "alerts@example.org", Origin: "https://store.example.org"}
	preview, err := m.preview()
	if err != nil {
		t.Fatal(err)
	}
	plain, err := preview.Encode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 256)
	for i := range data {
		data[i] = byte(i)
	}
	preview.Files = []outbound.File{{Name: "stock.bin", Type: "application/octet-stream", Data: data}}
	mixed, err := preview.Encode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	preview.Subject = "=?UTF-8?B?VGVh?= is back in stock"
	literal, err := preview.Encode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var input bytes.Buffer
	if err := json.NewEncoder(&input).Encode([][]byte{plain, mixed, literal}); err != nil {
		t.Fatal(err)
	}
	var args []string
	for _, pkg := range []string{"actionmailer", "activesupport", "actionview", "actionpack", "activejob", "activemodel"} {
		args = append(args, "-I"+filepath.Join(root, pkg, "lib"))
	}
	cmd := exec.CommandContext(t.Context(), "ruby", append(args, "testdata/preview.rb")...)
	cmd.Stdin = &input
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func TestRestockSubjectFallback(t *testing.T) {
	t.Parallel()
	ctx, db := t.Context(), testdb.Postgres(t, os.DirFS("../db/migrate"))
	for i, name := range []string{"Tea\r\nGreen", strings.Repeat("茶", 120)} {
		input := ProductInput{Name: name}
		p, err := input.Save(ctx, db, 0)
		if err != nil {
			t.Fatal(err)
		}
		// Each worker claims one notification from the same restock.
		for _, email := range []string{"ada@example.org", "grace@example.org"} {
			if err := Subscribe(ctx, db, p.ID, email); err != nil {
				t.Fatal(err)
			}
		}
		input.InventoryCount = 1
		if _, err := input.Save(ctx, db, p.ID); err != nil {
			t.Fatal(err)
		}
		var wire []byte
		m := RestockMailer{From: "alerts@example.org", Origin: "https://store.example.org", Send: func(_ context.Context, data []byte) error {
			wire = data
			return nil
		}}
		if worked, err := m.DeliverOne(ctx, db); err != nil || !worked {
			t.Fatalf("delivery worked=%v err=%v", worked, err)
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
		if worked, err := DeliverRestock(ctx, db); err != nil || !worked {
			t.Fatalf("capture worked=%v err=%v", worked, err)
		}
		captured, err := mailer.All(ctx, db)
		if err != nil || len(captured) != i+1 || captured[i].Subject != want {
			t.Fatal(captured, err)
		}
	}
}

func TestMailConfiguration(t *testing.T) {
	var m RestockMailer
	if worked, err := m.DeliverOne(t.Context(), nil); worked || err == nil {
		t.Fatal("missing transport consumed work")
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
	for _, header := range []string{"To: " + stop + ", x@example.org", "To: " + stop + "\r\nTo: x@example.org", "To: stop+token@example.net", "To: stop+@example.org", "Cc: " + stop} {
		msg, err := mail.ReadMessage(strings.NewReader(header + "\r\n\r\n"))
		if err != nil {
			t.Fatal(err)
		}
		if err := routeStop(t.Context(), nil, msg); !errors.Is(err, mailbox.ErrBounce) {
			t.Errorf("%s: %v", header, err)
		}
	}
}
