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
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/mailer"
)

type exchange struct {
	err      error
	envelope []string
	data     []byte
}

// A real TCP peer records commands independently of the decoded DATA.
// It withholds replies at two different points after seeing the terminator.
func (x *exchange) serve(l *net.TCPListener, fault string) (result error) {
	conn, err := l.Accept()
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, conn.Close()) }()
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
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		reply = "250 OK"
		switch {
		case strings.HasPrefix(line, "EHLO "), strings.HasPrefix(line, "HELO "):
			if fault == "greeting" {
				reply = "421 temporarily unavailable"
			} else if fault == "utf8" {
				reply = "250-localhost\r\n250 SMTPUTF8"
			}
		case strings.HasPrefix(line, "MAIL FROM:"), strings.HasPrefix(line, "RCPT TO:"):
			x.envelope = append(x.envelope, line)
			if fault == "recipient" && line == "RCPT TO:<archive@example.org>" {
				reply = "550 unknown archive@example.org"
			}
		case line == "DATA":
			if _, writeStringErr := io.WriteString(conn, "354 end with dot\r\n"); writeStringErr != nil {
				return writeStringErr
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
	defer testcases.Close(t, l)
	if setDeadlineErr := l.SetDeadline(time.Now().Add(10 * time.Second)); setDeadlineErr != nil {
		t.Fatal(setDeadlineErr)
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
	case "automatic":
		want[0] = "MAIL FROM:<>"
	case "recipient":
		want = want[:6]
	case "noUTF8", "greeting", "invalid":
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
	if (m.Header.Get("Auto-Submitted") == "auto-replied") != (fault == "automatic") || m.Header.Get("From") != "desk@example.org" {
		t.Fatal("automatic response headers")
	}
	if m.Header.Get("Message-ID") != "<ticket-74@example.org>" || m.Header.Get("Bcc") != "" || bytes.Contains(x.data, []byte("archive@example.org")) || bytes.Contains(x.data, []byte("secret@example.org")) || bytes.Contains(x.data, []byte("茶@example.org")) {
		t.Fatal("wrong message ID or private recipients exposed")
	}
	for key, addresses := range map[string][]string{"To": {"owner@example.org", "jo@example.org"}, "Cc": {"team@example.org", "help@example.org"}} {
		list, addressListErr := m.Header.AddressList(key)
		if addressListErr != nil || len(list) != len(addresses) {
			t.Fatal(key, list, addressListErr)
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
	for _, fault := range slices.Concat(smtpCases, []string{"automatic", "malformed", "utf8", "noUTF8", "greeting", "invalid"}) {
		t.Run(fault, func(t *testing.T) {
			observeSMTP(t, fault, func(port int) {
				m := ticketReply()
				m.AutoReply = fault == "automatic"
				m.Body = "Fixed\n.\n.still here"
				switch fault {
				case "utf8", "noUTF8", "greeting":
					m.Bcc[1].Address = "茶@example.org"
				case "invalid":
					m.ID = "bad"
				}
				conn, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(t.Context(), "tcp", "127.0.0.1:"+strconv.Itoa(port))
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if conn != nil {
						testcases.Close(t, conn)
					}
				}()
				if setDeadlineErr := conn.SetDeadline(time.Now().Add(5 * time.Second)); setDeadlineErr != nil {
					t.Fatal(setDeadlineErr)
				}
				client, err := smtp.NewClient(conn, "localhost")
				if err != nil {
					t.Fatal(err)
				}
				err = m.SendSMTP(client, time.Now())
				switch fault {
				case "greeting":
					if err == nil || !strings.Contains(err.Error(), "greeting") || errors.Is(err, mailer.ErrDeliveryUnknown) {
						t.Errorf("hidden greeting failure: %v", err)
					}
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
					quitErr := client.Quit()
					if quitErr == nil {
						conn = nil // Quit closed the socket.
					}
					if (quitErr != nil) != (fault == "quit") {
						t.Errorf("quit error %v", quitErr)
					}
				}
			})
		})
	}
}

func TestRailsSMTP(t *testing.T) {
	args := railsMailerArgs(t)
	for _, fault := range smtpCases {
		t.Run(fault, func(t *testing.T) {
			observeSMTP(t, fault, func(port int) {
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				// #nosec G204 -- Local reference script and the fixture's listening port.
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
