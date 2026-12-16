package mailbox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/mail"
	"strings"
	"testing"
)

func TestReceiptSource(t *testing.T) {
	ctx := t.Context()
	if _, ok := Current(ctx); ok {
		t.Fatal("unexpected receipt outside handler")
	}
	raw := []byte("Subject: private\r\n\tcontinued\r\nX-Trace: a\r\nX-Trace: b\r\n\r\nsecret\x00\xff")
	original := bytes.Clone(raw)
	err := routeSource(ctx, struct{}{}, Receipt{ID: 74, source: raw}, func(ctx context.Context, _ struct{}, msg *mail.Message) error {
		receipt, ok := Current(ctx)
		if !ok || receipt.ID != 74 {
			t.Fatal(receipt, ok)
		}
		clear(receipt.Source())
		clear(msg.Header)
		body, err := io.ReadAll(msg.Body)
		if err != nil || string(body) != "secret\x00\xff" || !bytes.Equal(receipt.Source(), original) {
			t.Fatal("source and parser share mutable bytes", err)
		}
		if got := fmt.Sprintf("%v %+v %#v", receipt, receipt, receipt); strings.Count(got, "mailbox.Receipt[redacted]") != 3 {
			t.Fatal("unredacted receipt")
		}
		data, err := json.Marshal(receipt)
		if err != nil || string(data) != `{"ID":74}` {
			t.Fatal("receipt metadata", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func BenchmarkReceiptSource(b *testing.B) {
	raw := append([]byte("Subject: ticket\r\n\r\n"), bytes.Repeat([]byte("a"), 1<<20)...)
	receipt := Receipt{ID: 74, source: raw}
	for _, archive := range []bool{false, true} {
		b.Run(fmt.Sprintf("archive=%t", archive), func(b *testing.B) {
			ctx := b.Context()
			handle := func(ctx context.Context, _ struct{}, msg *mail.Message) error {
				if msg.Header.Get("Subject") != "ticket" {
					b.Fatal("wrong subject")
				}
				if archive {
					r, ok := Current(ctx)
					if !ok || len(r.Source()) != len(raw) {
						b.Fatal("wrong source")
					}
				}
				return nil
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := routeSource(ctx, struct{}{}, receipt, handle); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
