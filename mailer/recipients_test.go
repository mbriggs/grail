package mailer_test

import (
	"bytes"
	"encoding/json"
	"net/mail"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/mailer"
)

func ticketReply() mailer.Message {
	return mailer.Message{
		From: "desk@example.org", ID: "ticket-74@example.org", Subject: "Re: ticket 74", Body: "Fixed",
		To:  []mail.Address{{Name: "Renée", Address: "owner@example.org"}, {Name: "Doe, Jo", Address: "jo@example.org"}},
		Cc:  []mail.Address{{Address: "team@example.org"}, {Address: "help@example.org"}},
		Bcc: []mail.Address{{Name: "Private watcher", Address: "archive@example.org"}, {Address: "secret@example.org"}},
	}
}

func TestRecipientLists(t *testing.T) {
	m := ticketReply()
	want := []string{"owner@example.org", "jo@example.org", "team@example.org", "help@example.org", "archive@example.org", "secret@example.org"}
	for mask := 1; mask < 8; mask++ {
		msg := m
		var dest []string
		for i, list := range []*[]mail.Address{&msg.To, &msg.Cc, &msg.Bcc} {
			if mask&(1<<i) == 0 {
				*list = nil
			} else {
				dest = append(dest, want[2*i:2*i+2]...)
			}
		}
		checkRecipients(t, msg, dest)
	}
	m.Recipient, m.RecipientName, m.To = "owner@example.org", "Renée", nil
	checkRecipients(t, m, slices.Delete(want, 1, 2))
}

func checkRecipients(t *testing.T, m mailer.Message, want []string) {
	t.Helper()
	got, err := m.Destinations()
	if err != nil || !slices.Equal(got, want) {
		t.Fatal(got, err)
	}
	got[0] = "mutated"
	wire, err := m.Encode(time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"Bcc:", "Private watcher", "archive@example.org", "secret@example.org", "mutated"} {
		if bytes.Contains(wire, []byte(private)) {
			t.Fatalf("unexpected %q in message", private)
		}
	}
	parsed, err := mail.ReadMessage(bytes.NewReader(wire))
	if err != nil {
		t.Fatal(err)
	}
	to := m.To
	if m.Recipient != "" {
		to = []mail.Address{{Address: m.Recipient, Name: m.RecipientName}}
	}
	for name, list := range map[string][]mail.Address{"To": to, "Cc": m.Cc} {
		if len(list) == 0 {
			if _, ok := parsed.Header[name]; ok {
				t.Fatal(name)
			}
			continue
		}
		addrs, err := parsed.Header.AddressList(name)
		if err != nil || len(addrs) != len(list) {
			t.Fatal(name, addrs, err)
		}
		for i, a := range addrs {
			if *a != list[i] {
				t.Fatal(name, a, list[i])
			}
		}
	}
}

func TestRecipientErrors(t *testing.T) {
	for _, mutate := range []func(*mailer.Message){
		func(m *mailer.Message) { m.To, m.Cc, m.Bcc = nil, nil, nil },
		func(m *mailer.Message) { m.Recipient = "extra@example.org" },
		func(m *mailer.Message) { m.RecipientName = "dangling" },
		func(m *mailer.Message) { m.Cc[1].Name = "a\r\nBcc: private" },
		func(m *mailer.Message) { m.To[1].Address = "x@example.org,y@example.org" },
		func(m *mailer.Message) { m.Bcc[1].Address = "secret\x00@example.org" },
		func(m *mailer.Message) { m.Bcc[1].Name = "\xff" },
	} {
		m := ticketReply()
		mutate(&m)
		if got, err := m.Destinations(); err == nil || got != nil || strings.Contains(err.Error(), "secret") {
			t.Fatal(got, err)
		}
		if wire, err := m.Encode(time.Now()); err == nil || wire != nil {
			t.Fatal(err)
		}
	}
}

func railsMailerArgs(t *testing.T) []string {
	t.Helper()
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	var args []string
	for _, pkg := range []string{"actionmailer", "activesupport", "actionview", "actionpack", "activejob", "activemodel"} {
		args = append(args, "-I"+filepath.Join(root, pkg, "lib"))
	}
	return args
}

func TestRailsRecipients(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "ruby", append(railsMailerArgs(t), "-e", `
require "action_mailer"
require "json"
class DeskMailer < ActionMailer::Base
 def ticket(blind)
   mail(from: "desk@example.org", subject: "Re: ticket 74", body: "Fixed",
        to: blind ? nil : ["Renée <owner@example.org>", '"Doe, Jo" <jo@example.org>'],
        cc: blind ? nil : ["team@example.org", "help@example.org"],
        bcc: ["Private watcher <archive@example.org>", "secret@example.org"])
 end
end
puts JSON.generate([false,true].map do |blind|
 m = DeskMailer.ticket(blind).message
 wire = Mail.read_from_string(m.encoded)
 [m.smtp_envelope_to, Array(wire.to), Array(wire.cc), Array(wire.bcc)]
end)
`)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	var ref [][][]string
	if err := json.Unmarshal(out, &ref); err != nil || len(ref) != 2 {
		t.Fatal(string(out), err)
	}
	for i, row := range ref {
		m := ticketReply()
		if i == 1 {
			m.To, m.Cc = nil, nil
		}
		dest, err := m.Destinations()
		if err != nil {
			t.Fatal(err)
		}
		wire, err := m.Encode(time.Now())
		if err != nil {
			t.Fatal(err)
		}
		msg, err := mail.ReadMessage(bytes.NewReader(wire))
		if err != nil {
			t.Fatal(err)
		}
		got := [][]string{dest}
		for _, field := range []string{"To", "Cc", "Bcc"} {
			addresses := []string{}
			if msg.Header.Get(field) != "" {
				parsed, err := msg.Header.AddressList(field)
				if err != nil {
					t.Fatal(err)
				}
				for _, a := range parsed {
					addresses = append(addresses, a.Address)
				}
			}
			got = append(got, addresses)
		}
		if !reflect.DeepEqual(got, row) {
			t.Fatalf("Grail %v, Rails %v", got, row)
		}
	}
}

func TestRailsFoldedSubject(t *testing.T) {
	msg := ticketReply()
	msg.Subject = strings.Repeat("茶 & café ", 80)
	wire, err := msg.Encode(time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "ruby", append(railsMailerArgs(t), "-e", `
require "action_mailer"
require "mail"
print Mail.read_from_string(STDIN.read).subject
`)...)
	cmd.Stdin = bytes.NewReader(wire)
	out, err := cmd.CombinedOutput()
	if err != nil || string(out) != msg.Subject {
		t.Fatal(err, string(out))
	}
}
