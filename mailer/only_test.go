package mailer

import (
	"context"
	"errors"
	"net/mail"
	"os"
	"slices"
	"testing"

	"github.com/mbriggs/grail/job"
)

func TestOnlyTo(t *testing.T) {
	t.Parallel()
	people := func(list ...string) (out []mail.Address) {
		for _, a := range list {
			out = append(out, mail.Address{Address: a})
		}
		return out
	}
	broken := errors.New("broken")
	for name, tt := range map[string]struct {
		message Message
		want    []string // Nil if it isn't sent.
	}{
		"listed":        {Message{To: people("Dana@Example.org")}, []string{"Dana@Example.org"}},
		"its domain":    {Message{To: people("sam@shop.example")}, []string{"sam@shop.example"}},
		"a stranger":    {Message{To: people("customer@example.net")}, nil},
		"a subdomain":   {Message{To: people("sam@mail.shop.example")}, nil},
		"a longer name": {Message{To: people("sam@notshop.example", "xdana@example.org")}, nil},
		"some":          {Message{To: people("customer@example.net", "dana@example.org"), Cc: people("other@example.net"), Bcc: people("other@example.net", "b@shop.example")}, []string{"dana@example.org", "b@shop.example"}},
		"only a copy":   {Message{To: people("customer@example.net"), Cc: people("dana@example.org")}, []string{"dana@example.org"}},
	} {
		var got []string
		send, err := OnlyTo(" dana@example.org, @Shop.example,", func(_ context.Context, m Message) error {
			got, _ = m.Destinations()
			return broken
		})
		if err != nil {
			t.Fatal(err)
		}
		before, _ := tt.message.Destinations()
		if err := send(t.Context(), tt.message); !slices.Equal(got, tt.want) || (err != nil) != (tt.want != nil) {
			t.Errorf("%s: sent to %q, want %q, %v", name, got, tt.want, err)
		}
		if after, _ := tt.message.Destinations(); !slices.Equal(before, after) {
			t.Errorf("%s: changed the caller's message to %q", name, after)
		}
	}
	send := func(context.Context, Message) error {
		t.Error("sent a message with two addresses in one")
		return nil
	}
	only, err := OnlyTo("@example.org", send)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []Message{{To: people("victim@example.net,a@example.org")}, {To: people("dana@example.org"), Bcc: people("<victim@example.net>@example.org")}, {}} {
		if err := only(t.Context(), m); !job.IsNotApplied(err) {
			t.Errorf("%v: %v", m.To, err)
		}
	}
	for _, list := range []string{"", " , ", "dana", "@", "dana@example.org,sam@", "Dana <dana@example.org>"} {
		if _, err := OnlyTo(list, send); err == nil {
			t.Errorf("accepted %q", list)
		}
	}
	if _, err := OnlyTo("dana@example.org", nil); err == nil {
		t.Error("accepted no send function")
	}
}

func TestDeliveryOnlyTo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	env := map[string]string{"OUTBOX": dir, "MAIL_ONLY_TO": "dana@example.org"}
	delivery, err := OpenDelivery(func(key string) string { return env[key] }, "OUTBOX")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = delivery.Close() }()
	for i, to := range []string{"customer@example.net", "dana@example.org"} {
		m := Message{ID: "a@example.org", From: mail.Address{Address: "shop@example.org"}, To: []mail.Address{{Address: to}}, Subject: "Hi", Body: "Hi"}
		if err := delivery.Send(t.Context(), m); err != nil {
			t.Fatal(to, err)
		}
		if files, err := os.ReadDir(dir); err != nil || len(files) != i {
			t.Fatalf("after %s there are %d files, %v", to, len(files), err)
		}
	}
	env["MAIL_ONLY_TO"] = ","
	if _, err := OpenDelivery(func(key string) string { return env[key] }, "OUTBOX"); err == nil {
		t.Error("opened with a list that has nobody in it")
	}
}
