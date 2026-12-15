package mailbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/mail"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"grail/job"
)

type applicationMailbox struct {
	Mail *mail.Message
	Tx   pgx.Tx
}

func (m applicationMailbox) matches(target string) bool {
	for _, key := range []string{"To", "Cc", "Bcc", "X-Original-To", "X-Forwarded-To"} {
		for _, raw := range m.Mail.Header[key] {
			addresses, err := mail.ParseAddressList(raw)
			if err != nil {
				continue
			}
			for _, addr := range addresses {
				if strings.EqualFold(addr.Address, target) {
					return true
				}
			}
		}
	}
	return false
}

type ticketsMailbox struct{ applicationMailbox }

func (m ticketsMailbox) Process(ctx context.Context) error {
	return recordRoute(ctx, m.Tx, "tickets", m.Mail)
}

func recordRoute(ctx context.Context, tx pgx.Tx, name string, msg *mail.Message) error {
	body, err := io.ReadAll(msg.Body)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "INSERT INTO effects(route,body) VALUES($1,$2)", name, body)
	return err
}

// Both branches match the first message. A failure in the selected
// mailbox must never fall through to the ordinary function.
func routeMessage(ctx context.Context, tx pgx.Tx, msg *mail.Message) error {
	app := applicationMailbox{msg, tx}
	switch {
	case app.matches("tickets@example.org"):
		return (ticketsMailbox{app}).Process(ctx)
	case app.matches("help@example.org"):
		return recordRoute(ctx, tx, "help", msg)
	default:
		return ErrBounce
	}
}

var headers = []string{
	"To: help@example.org\r\nCc: TICKETS@example.org",
	"To: Help Desk <help@example.org>",
	"Bcc: tickets@example.org",
	"X-Original-To: tickets@example.org",
	"X-Forwarded-To: help@example.org",
	"To: missing@example.org",
}

var expected = []string{"tickets", "help", "tickets", "tickets", "help", "bounced"}

func TestMailboxHandlers(t *testing.T) {
	ctx := t.Context()
	db := database(t)
	if _, err := db.Exec(ctx, "CREATE TABLE effects(route text,body bytea)"); err != nil {
		t.Fatal(err)
	}
	r := Router{Attempts: 2, Wait: job.Fixed(0, 0)}
	for i, h := range headers {
		raw := []byte(h + "\r\n\r\nreply")
		if fresh, err := Receive(ctx, db, raw); err != nil || !fresh {
			t.Fatal(fresh, err)
		}
		if i == 0 {
			abort := errors.New("retry")
			worked, err := r.ProcessOne(ctx, db, func(ctx context.Context, tx pgx.Tx, msg *mail.Message) error {
				if err := routeMessage(ctx, tx, msg); err != nil {
					return err
				}
				return abort
			})
			if !worked || !errors.Is(err, abort) {
				t.Fatal(worked, err)
			}
		}
		if worked, err := r.ProcessOne(ctx, db, routeMessage); err != nil || !worked {
			t.Fatal(worked, err)
		}
		var got string
		err := db.QueryRow(ctx, `SELECT CASE WHEN status='delivered' THEN
 (SELECT route FROM effects WHERE body='reply') ELSE status END FROM grail_mailbox.inbound_emails WHERE source=$1`, raw).Scan(&got)
		if err != nil || got != expected[i] {
			t.Fatalf("%s got %q: %v", h, got, err)
		}
		if _, err := db.Exec(ctx, "DELETE FROM effects"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRailsMailboxRoutes(t *testing.T) {
	root := os.Getenv("GRAIL_RAILS_ROOT")
	if root == "" {
		t.Skip("set GRAIL_RAILS_ROOT for Action Mailbox routes")
	}
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+filepath.Join(root, "actionmailbox/lib"), "-I"+filepath.Join(root, "activesupport/lib"), "testdata/routes.rb")
	input, err := json.Marshal(headers)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.CombinedOutput()
	var got []string
	if err != nil || json.Unmarshal(out, &got) != nil || !slices.Equal(got, expected) {
		t.Fatal(err, string(out))
	}
}
