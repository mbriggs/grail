package mailer_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/mailer"
)

type exchange struct {
	envelope []string
	data     []byte
	err      error
}

// A real TCP peer records commands independently of the decoded DATA.
// It withholds replies at two different points after seeing the terminator.
func (x *exchange) serve(l *net.TCPListener, fault string) error {
	conn, err := l.Accept()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	r := textproto.NewReader(bufio.NewReader(conn))
	reply := "220 localhost ready"
	for {
		if _, err := fmt.Fprintf(conn, "%s\r\n", reply); err != nil {
			return err
		}
		line, err := r.ReadLine()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		reply = "250 OK"
		switch {
		case strings.HasPrefix(line, "EHLO "), strings.HasPrefix(line, "HELO "):
			if fault == "utf8" {
				reply = "250-localhost\r\n250 SMTPUTF8"
			}
		case strings.HasPrefix(line, "MAIL FROM:"), strings.HasPrefix(line, "RCPT TO:"):
			x.envelope = append(x.envelope, line)
			if fault == "recipient" && line == "RCPT TO:<archive@example.org>" {
				reply = "550 unknown archive@example.org"
			}
		case line == "DATA":
			if _, err := io.WriteString(conn, "354 end with dot\r\n"); err != nil {
				return err
			}
			x.data, err = r.ReadDotBytes()
			if err != nil {
				return err
			}
			switch fault {
			case "lost":
				return nil
			case "defer":
				reply = "451 try again"
			case "malformed":
				reply = "not a status"
			}
		case line == "QUIT":
			if fault == "quit" {
				return nil
			}
			_, err = io.WriteString(conn, "221 goodbye\r\n")
			return err
		default:
			return fmt.Errorf("unexpected command %q", line)
		}
	}
}

func observeSMTP(t *testing.T, fault string, send func(int)) {
	t.Helper()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan exchange, 1)
	go func() { var x exchange; x.err = x.serve(l, fault); done <- x }()
	send(l.Addr().(*net.TCPAddr).Port)
	x := <-done
	if x.err != nil {
		t.Fatal(x.err)
	}
	want := []string{"MAIL FROM:<desk@example.org>", "RCPT TO:<owner@example.org>", "RCPT TO:<jo@example.org>", "RCPT TO:<team@example.org>", "RCPT TO:<help@example.org>", "RCPT TO:<archive@example.org>", "RCPT TO:<secret@example.org>"}
	switch fault {
	case "recipient":
		want = want[:6]
	case "noUTF8", "invalid":
		want = nil
	case "utf8":
		want[0] += " SMTPUTF8"
		want[6] = "RCPT TO:<茶@example.org>"
	}
	if !slices.Equal(x.envelope, want) {
		t.Fatalf("commands %q, want %q", x.envelope, want)
	}
	if fault == "recipient" || len(want) == 0 {
		if x.data != nil {
			t.Fatal("sent after refusal")
		}
		return
	}
	m, err := mail.ReadMessage(bytes.NewReader(x.data))
	if err != nil {
		t.Fatal(err)
	}
	if m.Header.Get("Message-ID") != "<ticket-74@example.org>" || m.Header.Get("Bcc") != "" || bytes.Contains(x.data, []byte("archive@example.org")) || bytes.Contains(x.data, []byte("secret@example.org")) || bytes.Contains(x.data, []byte("茶@example.org")) {
		t.Fatal("wrong message ID or private recipients exposed")
	}
	for key, addresses := range map[string][]string{"To": {"owner@example.org", "jo@example.org"}, "Cc": {"team@example.org", "help@example.org"}} {
		list, err := m.Header.AddressList(key)
		if err != nil || len(list) != len(addresses) {
			t.Fatal(key, list, err)
		}
		for i, a := range list {
			if a.Address != addresses[i] {
				t.Fatal(key, a)
			}
		}
	}
	body, err := io.ReadAll(m.Body)
	if err != nil || strings.TrimSuffix(string(body), "\n") != "Fixed\n.\n.still here" {
		t.Fatalf("body %q: %v", body, err)
	}
}

var smtpCases = []string{"accepted", "recipient", "defer", "lost", "quit"}

func TestSMTP(t *testing.T) {
	for _, fault := range slices.Concat(smtpCases, []string{"malformed", "utf8", "noUTF8", "invalid"}) {
		t.Run(fault, func(t *testing.T) {
			observeSMTP(t, fault, func(port int) {
				m := ticketReply()
				m.Body = "Fixed\n.\n.still here"
				switch fault {
				case "utf8", "noUTF8":
					m.Bcc[1].Address = "茶@example.org"
				case "invalid":
					m.ID = "bad"
				}
				conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 3*time.Second)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
					t.Fatal(err)
				}
				client, err := smtp.NewClient(conn, "localhost")
				if err != nil {
					t.Fatal(err)
				}
				err = m.SendSMTP(client, time.Now())
				switch fault {
				case "invalid", "noUTF8":
					if err == nil || errors.Is(err, mailer.ErrDeliveryUnknown) {
						t.Errorf("expected preflight rejection, got %v", err)
					}
				case "lost", "malformed":
					if !errors.Is(err, mailer.ErrDeliveryUnknown) {
						t.Errorf("missing uncertainty: %v", err)
					}
				case "recipient", "defer":
					code := map[string]int{"recipient": 550, "defer": 451}[fault]
					if r, ok := errors.AsType[*textproto.Error](err); !ok || r.Code != code || strings.Contains(err.Error(), "archive") {
						t.Errorf("expected redacted %d, got %v", code, err)
					}
				default:
					if err != nil {
						t.Fatal(err)
					}
					if err := client.Quit(); (err != nil) != (fault == "quit") {
						t.Errorf("quit error %v", err)
					}
				}
			})
		})
	}
}

func TestRailsSMTP(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	var args []string
	for _, pkg := range []string{"actionmailer", "activesupport", "actionview", "actionpack", "activejob", "activemodel"} {
		args = append(args, "-I"+filepath.Join(root, pkg, "lib"))
	}
	for _, fault := range smtpCases {
		t.Run(fault, func(t *testing.T) {
			observeSMTP(t, fault, func(port int) {
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, "ruby", append(args, "testdata/smtp.rb", strconv.Itoa(port))...)
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("%v: %s", err, out)
				}
				want := map[string]string{"accepted": "accepted", "recipient": "Net::SMTPFatalError", "defer": "Net::SMTPServerBusy", "lost": "EOFError", "quit": "EOFError"}[fault]
				if strings.TrimSpace(string(out)) != want {
					t.Errorf("Rails got %s, want %s", out, want)
				}
			})
		})
	}
}
