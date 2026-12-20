package mailbox

import (
	"fmt"
	"net/mail"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mbriggs/grail/internal/errtree"
)

func TestRecipientNames(t *testing.T) {
	list, err := Recipients(mail.Header{"To": {"=?UTF-8?Q?Caf=C3=A9?= <help@example.org>"}, "Bcc": {`"tickets@example.org" <private@example.org>`}})
	if err != nil || len(list) != 2 || list[0].Name != "Café" || list.Contains("tickets@example.org") || !list.Contains("PRIVATE@example.org") {
		t.Fatal("display name affected routing", err)
	}
	if strings.Contains(fmt.Sprintf("%v %+v %#v", list, list, list), "example.org") {
		t.Fatal("printed blind recipients")
	}
}

func TestRecipientCharset(t *testing.T) {
	for _, key := range []string{"To", "X-Original-To"} {
		list, err := Recipients(mail.Header{key: {"=?Windows-1252?Q?Price_=80?= <help@example.org>"}})
		if err != nil || len(list) != 1 || list[0].Name != "Price €" {
			t.Fatal(key, err)
		}
		for _, field := range []string{"=?windows-1252?Q?a=0Ab?= <help@example.org>", "=?unknown?Q?name?= <help@example.org>"} {
			if got, err := Recipients(mail.Header{key: {field}, "Cc": {"other@example.org"}}); !errtree.Exact(err, ErrBounce) || got != nil {
				t.Fatal(key, err)
			}
		}
	}
}

func FuzzRecipients(f *testing.F) {
	for i, field := range []string{"Desk <help@example.org>", "a@example.org, b@example.org", "undisclosed-recipients:;", "", "=?UTF-8?Q?b=0D=0Ac?= <b@example.org>", "bad <", "\"Name, Jo\" <j@example.org>", "owner@example.org\x00"} {
		f.Add(field, uint8(i))
	}
	f.Fuzz(func(t *testing.T, field string, choice uint8) {
		if len(field) > 4096 {
			return
		}
		keys := [...]string{"To", "Cc", "Bcc", "X-Original-To", "X-Forwarded-To"}
		key := keys[int(choice)%len(keys)]
		h := mail.Header{key: {field}}
		single, err := Recipients(h)
		if err != nil {
			if single != nil || !errtree.Exact(err, ErrBounce) {
				t.Fatal("partial input accepted")
			}
		} else {
			for _, a := range single {
				for _, value := range []string{a.Address, a.Name} {
					if !utf8.ValidString(value) || strings.ContainsAny(value, "\x00\n\r") {
						t.Fatal("invalid parsed text")
					}
				}
			}
		}
		// A valid recipient in a different field must never rescue a
		// malformed field. Repetition is meaningful only for forwarding hops.
		if key == "To" {
			h["Cc"] = []string{"after@example.org"}
		} else {
			h["To"] = []string{"before@example.org"}
		}
		combined, combinedErr := Recipients(h)
		if !errtree.Exact(combinedErr, err) || err != nil && combined != nil {
			t.Fatal("changed validity after adding a recipient")
		}
		if err == nil {
			if len(combined) != len(single)+1 {
				t.Fatal("wrong recipient count")
			}
			if key == "To" {
				combined = combined[:len(single)]
			} else {
				combined = combined[1:]
			}
			for i := range single {
				if *combined[i] != *single[i] {
					t.Fatal("changed recipient order")
				}
			}
		}
		h = mail.Header{key: {field, field}}
		repeated, repeatErr := Recipients(h)
		if strings.HasPrefix(key, "X-") && err == nil {
			if repeatErr != nil || !slices.EqualFunc(repeated, append(single, single...), func(a, b *mail.Address) bool { return *a == *b }) {
				t.Fatal("forwarding order lost")
			}
		} else if !errtree.Exact(repeatErr, ErrBounce) || repeated != nil {
			t.Fatal("ambiguous recipient accepted")
		}
	})
}
