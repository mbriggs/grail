package mailer_test

import (
	"bytes"
	"encoding/json"
	"net/mail"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/mailer"
)

const parentID = "Message-ID: <current@example.org>\r\n"

var threadCases = []struct{ headers, want string }{
	{"", ""},
	{parentID, "current@example.org"},
	{parentID + "In-Reply-To: <old@example.org>\r\n", "old@example.org current@example.org"},
	{parentID + "In-Reply-To: <a@example.org> <b@example.org>\r\n", "current@example.org"},
	{parentID + "References: <first@example.org>\r\n\t<second@example.org>\r\nIn-Reply-To: <ignored@example.org>\r\n", "first@example.org second@example.org current@example.org"},
}

func TestThread(t *testing.T) {
	for _, tc := range threadCases {
		const unrelated = "Reply-To: outsider@example.org\r\nFrom: unknown@example.org\r\nTo: other@example.org\r\nSubject: Other ticket\r\n\r\n"
		parent, err := mail.ReadMessage(strings.NewReader(tc.headers + unrelated))
		if err != nil {
			t.Fatal(err)
		}
		m := ticketReply()
		m.InReplyTo = "previous@example.org"
		m.References = []string{m.InReplyTo}
		reply, err := m.WithParent(parent.Header)
		if err != nil {
			t.Fatal(err)
		}
		want := strings.Fields(tc.want)
		if !slices.Equal(reply.References, want) || m.References[0] != "previous@example.org" || m.InReplyTo != "previous@example.org" {
			t.Fatal(tc.headers, reply.References)
		}
		checkThread(t, reply, want)
		reply.InReplyTo, reply.References = "", nil
		if !reflect.DeepEqual(reply, ticketReply()) {
			t.Fatal("parent changed unrelated fields")
		}
	}
}

func checkThread(t *testing.T, m mailer.Message, refs []string) {
	t.Helper()
	wire, err := m.Encode(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := mail.ReadMessage(bytes.NewReader(wire))
	if err != nil {
		t.Fatal(err)
	}
	h := parsed.Header
	if len(refs) == 0 {
		if h["In-Reply-To"] != nil || h["References"] != nil {
			t.Fatal("stale thread")
		}
		return
	}
	if len(h["In-Reply-To"]) != 1 || h.Get("In-Reply-To") != "<"+refs[len(refs)-1]+">" || len(h["References"]) != 1 || h.Get("References") != "<"+strings.Join(refs, "> <")+">" {
		t.Fatal(h)
	}
}

// A sender's odd headers must not keep an answer from going out.
func TestUnusableThread(t *testing.T) {
	for _, tc := range []struct {
		h    mail.Header
		want []string
	}{
		{mail.Header{"Message-Id": {"<a@b>", "<b@c>"}}, nil},
		{mail.Header{"Message-Id": {"<a@b> <b@c>"}}, nil},
		{mail.Header{"Message-Id": {"<no-at-sign>"}}, nil},
		{mail.Header{"Message-Id": {"<>"}}, nil},
		{mail.Header{"Message-Id": {" "}}, nil},
		{mail.Header{"Message-Id": {"<a@b"}}, nil},
		{mail.Header{"Message-Id": {"<a@b>"}, "References": {"<x@y>", "<z@w>"}}, []string{"a@b"}},
		{mail.Header{"Message-Id": {"<a@b>"}, "In-Reply-To": {"missing"}}, []string{"a@b"}},
		{mail.Header{"Message-Id": {"<a@b>"}, "References": {"<x@y><z@w>\r\n <v@u>"}}, []string{"x@y", "z@w", "v@u", "a@b"}},
		{mail.Header{"Message-Id": {"<a@b>"}, "References": {"<x@y> <bad> <z@w"}}, []string{"x@y", "a@b"}},
		{mail.Header{"Message-Id": {"<a@b>"}, "References": {"<x@y> <bad <z@w>"}}, []string{"x@y", "z@w", "a@b"}},
	} {
		reply, err := ticketReply().WithParent(tc.h)
		if err != nil || !slices.Equal(reply.References, tc.want) {
			t.Error(tc.h, reply.References, err)
			continue
		}
		checkThread(t, reply, tc.want)
	}
}

func TestInvalidThread(t *testing.T) {
	for _, bad := range []string{"<x@example.org>", "a@b\r\nBcc: copy@example.org", "é@example.org", "invalid", strings.Repeat("a", 980) + "@x"} {
		m := ticketReply()
		m.InReplyTo = bad
		if b, err := m.Encode(time.Now()); err == nil || b != nil {
			t.Fatal("invalid parent")
		}
		m.InReplyTo = ""
		m.References = []string{"ok@example.org", bad}
		if b, err := m.Encode(time.Now()); err == nil || b != nil {
			t.Fatal("invalid ancestor")
		}
	}
}

func TestRailsThread(t *testing.T) {
	var input []string
	for _, tc := range threadCases {
		input = append(input, tc.headers+"From: sender@example.org\r\nTo: desk@example.org\r\n\r\nquestion")
	}
	cmd := testcases.Ruby(t.Context(), append(railsMailerArgs(t), "testdata/thread.rb")...)
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(input); err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = &buf
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var rows [][]string
	if err := json.Unmarshal(out, &rows); err != nil || len(rows) != len(input) {
		t.Fatal(err, string(out))
	}
	for i, row := range rows {
		parent, err := mail.ReadMessage(strings.NewReader(input[i]))
		if err != nil {
			t.Fatal(err)
		}
		m, err := ticketReply().WithParent(parent.Header)
		if err != nil || len(row) == 0 || row[0] != m.InReplyTo || !slices.Equal(row[1:], m.References) {
			t.Fatal(i, err, row, m.InReplyTo, m.References)
		}
		checkThread(t, m, row[1:])
	}
}

// An accepted thread must survive wire folding and another generation.
// Only the identifiers can cross from the original message to a reply.
func FuzzReplyThread(f *testing.F) {
	f.Add("<sender@example.org>", "<first@example.org> <last@example.org>")
	f.Add("<a@b>", "<a@b>\r\nBcc: leak@example.org")
	f.Add("<a@b>", "")
	f.Add("<a@b>", strings.Repeat("<long@example.org> ", 80))
	f.Fuzz(func(t *testing.T, parent, refs string) {
		h := mail.Header{"Message-Id": {parent}}
		if refs != "" {
			h["References"] = []string{refs}
		}
		m := mailer.Message{From: mail.Address{Address: "desk@example.org"}, To: []mail.Address{{Address: "owner@example.org"}}, ID: "answer@example.org", Body: "Fixed"}
		reply, err := m.WithParent(h)
		if err != nil {
			return
		}
		wire, err := reply.Encode(time.Unix(0, 0))
		if err != nil {
			t.Fatal(err)
		}
		for line := range bytes.Lines(wire) {
			if len(line) > 1000 {
				t.Fatal("unfolded thread")
			}
		}
		parsed, err := mail.ReadMessage(bytes.NewReader(wire))
		if err != nil {
			t.Fatal(err)
		}
		if parsed.Header.Get("To") != m.To[0].Address || parsed.Header["Bcc"] != nil || parsed.Header["Cc"] != nil {
			t.Fatal("address changed")
		}
		if reply.InReplyTo == "" && parsed.Header["In-Reply-To"] != nil {
			t.Fatal("a thread without a parent")
		}
		next, err := m.WithParent(parsed.Header)
		if err != nil || next.InReplyTo != m.ID || !slices.Equal(next.References, append(reply.References, m.ID)) {
			t.Fatal("lost thread", err)
		}
	})
}
