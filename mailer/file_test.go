package mailer_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/mail"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/mailer"
)

func openOutbox(t *testing.T) *os.Root {
	t.Helper()
	dir, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testcases.Close(t, dir) })
	return dir
}

func outboxFile(t *testing.T, dir *os.Root) (string, []byte) {
	t.Helper()
	files, err := fs.ReadDir(dir.FS(), ".")
	if err != nil || len(files) != 1 {
		t.Fatal(len(files), err)
	}
	name := files[0].Name()
	info, err := files[0].Info()
	if err != nil || !strings.HasSuffix(name, ".eml") || strings.Contains(name, "@") || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		t.Fatal(name, info, err)
	}
	data, err := dir.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return name, data
}

func TestFileDelivery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := openOutbox(t)
	send := mailer.FileDelivery(dir)
	msg := ticketReply()
	msg.ID = "dept/a" + strings.Repeat("b", 260) + "@example.org"
	if err := send(ctx, msg); err != nil {
		t.Fatal(err)
	}
	name, original := outboxFile(t, dir)
	if !bytes.Contains(original, []byte("Message-ID: <"+msg.ID+">")) || bytes.Contains(original, []byte("archive@example.org")) {
		t.Fatal("incorrect headers")
	}
	msg.Body = "new text"
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := send(canceled, msg); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	invalid := msg
	invalid.Subject = "bad\nsubject"
	if send(ctx, invalid) == nil || mailer.FileDelivery(nil)(ctx, msg) == nil {
		t.Fatal("accepted invalid delivery")
	}
	if _, data := outboxFile(t, dir); !bytes.Equal(data, original) {
		t.Fatal("replaced a valid message on failure")
	}
	if err := send(ctx, msg); err != nil {
		t.Fatal(err)
	}
	if other, data := outboxFile(t, dir); other != name || !bytes.Contains(data, []byte(msg.Body)) {
		t.Fatal("retry failed")
	}
	// Force rename to fail after writing and closing the temporary file.
	if err := dir.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := dir.Mkdir(name, 0700); err != nil {
		t.Fatal(err)
	}
	if err := send(ctx, msg); err == nil {
		t.Fatal("overwrote directory")
	}
	if files, err := fs.ReadDir(dir.FS(), "."); err != nil || len(files) != 1 || !files[0].IsDir() {
		t.Fatal("temporary file survived", err)
	}
}

func TestConcurrentFileDelivery(t *testing.T) {
	t.Parallel()
	dir := openOutbox(t)
	send := mailer.FileDelivery(dir)
	m := ticketReply()
	m.Body = strings.Repeat("before\r\n", 1024)
	if err := send(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	name, _ := outboxFile(t, dir)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 8 {
		wg.Go(func() {
			<-start
			next := m
			next.Body = strings.Repeat(string(rune('A'+i))+"\r\n", 1024)
			if err := send(t.Context(), next); err != nil {
				t.Error(err)
			}
		})
	}
	close(start)
	for range 32 {
		wire, err := dir.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		_, body, ok := bytes.Cut(wire, []byte("\r\n\r\n"))
		line, _, _ := bytes.Cut(body, []byte("\r\n"))
		if !ok || len(line) == 0 || !bytes.Equal(body, bytes.Repeat(append(bytes.Clone(line), '\r', '\n'), 1024)) {
			t.Fatal("partial or mixed message", len(body))
		}
	}
	wg.Wait()
	outboxFile(t, dir)
}

func TestRailsFileDelivery(t *testing.T) {
	t.Parallel()
	cmd := exec.CommandContext(t.Context(), "ruby", append(railsMailerArgs(t), "-e", `
require "action_mailer"
class DeskMailer < ActionMailer::Base
  def ticket
    mail(from: "desk@example.org", to: "owner@example.org", bcc: "archive@example.org",
         subject: "Re: ticket 74", body: "Fixed", delivery_method: :file,
         delivery_method_options: { location: ARGV.fetch(0) })
  end
end
DeskMailer.ticket.deliver_now
files = Dir.children(ARGV.first).sort
raise files.inspect unless files == %w[archive@example.org owner@example.org]
wire = File.binread(File.join(ARGV.first,files.first))
raise if wire != File.binread(File.join(ARGV.first,files.last))
STDOUT.write(wire)
`, t.TempDir())...)
	ref, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(ref))
	}
	dir := openOutbox(t)
	m := ticketReply()
	m.To, m.Cc = []mail.Address{{Address: "owner@example.org"}}, nil
	m.Bcc = []mail.Address{{Address: "archive@example.org"}}
	if err := mailer.FileDelivery(dir)(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	_, data := outboxFile(t, dir)
	for _, wire := range [][]byte{ref, data} {
		msg, err := mail.ReadMessage(bytes.NewReader(wire))
		if err != nil {
			t.Fatal(err)
		}
		for field, want := range map[string]string{"From": m.From.Address, "To": m.To[0].Address, "Bcc": "", "Subject": m.Subject} {
			if got := msg.Header.Get(field); got != want {
				t.Errorf("%s: got %q want %q", field, got, want)
			}
		}
		if !bytes.Contains(wire, []byte("\r\n\r\nFixed")) {
			t.Error("missing body")
		}
	}
}
