package mailbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/mail"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/job"
)

type applicationMailbox struct {
	Mail *mail.Message
	Tx   pgx.Tx
}

type ticketsMailbox struct{ applicationMailbox }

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
	recipients, err := Recipients(msg.Header)
	if err != nil {
		return err
	}
	switch {
	case recipients.Contains("tickets@example.org"):
		return (ticketsMailbox{applicationMailbox{msg, tx}}).Process(ctx)
	case recipients.Contains("help@example.org"):
		return recordRoute(ctx, tx, "help", msg)
	default:
		return ErrBounce
	}
}

type routeCase struct {
	header    string
	route     string
	rails     string   // upstream route when it differs
	addresses []string // nil rejects the whole input
}

var routeCases = []routeCase{
	{header: "To: help@example.org\r\nCc: TICKETS@example.org", route: "tickets", addresses: []string{"help@example.org", "TICKETS@example.org"}},
	{header: "To: \r\nCc: help@example.org", route: "help", addresses: []string{"help@example.org"}},
	{header: "To: tickets@example.org\r\nCc: ", route: "tickets", addresses: []string{"tickets@example.org"}},
	{header: "To: =?ISO-8859-1?Q?Caf=E9?= <help@example.org>", route: "help", addresses: []string{"help@example.org"}},
	{header: "To: =?windows-1252?Q?Caf=E9?= <help@example.org>", route: "help", addresses: []string{"help@example.org"}},
	{header: "To: Help Desk <help@example.org>", route: "help", addresses: []string{"help@example.org"}},
	{header: "Bcc: tickets@example.org", route: "tickets", addresses: []string{"tickets@example.org"}},
	{header: "X-Original-To: tickets@example.org", route: "tickets", addresses: []string{"tickets@example.org"}},
	{header: "X-Forwarded-To: help@example.org", route: "help", addresses: []string{"help@example.org"}},
	{header: "To: missing@example.org", route: "bounced", addresses: []string{"missing@example.org"}},
	{header: "X-Forwarded-To: other@example.org\r\nBcc: tickets@example.org\r\nX-Original-To: help@example.org\r\nCc: copy@example.org\r\nTo: \"Doe, Jo\" <jo@example.org>,\r\n help@example.org", route: "tickets", addresses: []string{"jo@example.org", "help@example.org", "copy@example.org", "tickets@example.org", "help@example.org", "other@example.org"}},
	{header: "X-Forwarded-To: help@example.org\r\nX-Forwarded-To: tickets@example.org", route: "tickets", addresses: []string{"help@example.org", "tickets@example.org"}},
	{header: "X-Original-To: help@example.org\r\nX-Original-To: tickets@example.org", route: "tickets", addresses: []string{"help@example.org", "tickets@example.org"}},
	{header: "To: undisclosed-recipients:;\r\nBcc: \r\nCc: help@example.org", route: "help", addresses: []string{"help@example.org"}},
	{header: "To: Desk: help@example.org, tickets@example.org;", route: "tickets", addresses: []string{"help@example.org", "tickets@example.org"}},
	{header: "From: tickets@example.org\r\nReply-To: help@example.org", route: "bounced", addresses: []string{}},
	{header: "To: tickets@example.org\r\nTo: help@example.org", route: "bounced", rails: "help"},
	{header: "Cc: tickets@example.org\r\nCc: help@example.org", route: "bounced", rails: "help"},
	{header: "Bcc: tickets@example.org\r\nBcc: help@example.org", route: "bounced", rails: "help"},
	{header: "To: broken <\r\nCc: help@example.org", route: "bounced", rails: "help"},
	{header: "To: tickets@example.org\r\nX-Forwarded-To: help@example.org, other@example.org", route: "bounced", rails: "tickets"},
	{header: "X-Original-To: Help Desk <help@example.org>", route: "help", addresses: []string{"help@example.org"}, rails: "bounced"},
	{header: "To: help@example.org\r\nBcc: bad", route: "bounced", rails: "help"},
}

func TestRecipients(t *testing.T) {
	for _, tc := range routeCases {
		msg, err := mail.ReadMessage(strings.NewReader(tc.header + "\r\n\r\nreply"))
		if err != nil {
			t.Fatal(err)
		}
		got, err := Recipients(msg.Header)
		if tc.addresses == nil {
			if got != nil || !errtree.Exact(err, ErrBounce) {
				t.Errorf("%q returned a partial or ambiguous route", tc.header)
			}
			continue
		}
		if err != nil || len(got) != len(tc.addresses) {
			t.Errorf("%q: %v, %v", tc.header, got, err)
			continue
		}
		for i, want := range tc.addresses {
			if got[i].Address != want || !got.Contains(strings.ToUpper(want)) {
				t.Errorf("%q: address %d = %q, want %q", tc.header, i, got[i].Address, want)
			}
		}
	}
}

func TestMailboxHandlers(t *testing.T) {
	ctx := t.Context()
	db := database(t)
	if _, err := db.Exec(ctx, ticketSchema+"CREATE TABLE effects(route text,body bytea)"); err != nil {
		t.Fatal(err)
	}
	r := Router{Attempts: 2, Wait: job.Fixed(0, 0)}
	for i, tc := range routeCases {
		h := tc.header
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
 (SELECT route FROM effects WHERE body='reply' UNION ALL SELECT 'tickets' FROM ticket_parts WHERE data='reply') ELSE status END FROM grail_mailbox.inbound_emails WHERE source=$1`, raw).Scan(&got)
		if err != nil || got != tc.route {
			t.Fatalf("%s got %q: %v", h, got, err)
		}
		if _, err := db.Exec(ctx, "DELETE FROM effects; DELETE FROM ticket_parts; DELETE FROM tickets"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRailsMailboxRoutes(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	cmd := testcases.Ruby(t.Context(), "-I"+filepath.Join(root, "actionmailbox/lib"), "-I"+filepath.Join(root, "activesupport/lib"), "testdata/routes.rb")
	var headers []string
	for _, tc := range routeCases {
		headers = append(headers, tc.header)
	}
	input, err := json.Marshal(headers)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.CombinedOutput()
	var got []struct {
		Route     string
		Addresses []string
	}
	if err != nil || json.Unmarshal(out, &got) != nil || len(got) != len(routeCases) {
		t.Fatal(err, string(out))
	}

	for i, tc := range routeCases {
		want := tc.route
		if tc.rails != "" {
			want = tc.rails
		}
		if got[i].Route != want || tc.addresses != nil && !slices.Equal(got[i].Addresses, tc.addresses) {
			t.Errorf("%q: Rails got %v, want %s %v", tc.header, got[i], want, tc.addresses)
		}
	}
}
