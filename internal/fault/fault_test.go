package fault_test

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/internal/fault"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestMain(m *testing.M) { os.Exit(testcases.Run(m, nil)) }

func TestCancelHandshake(t *testing.T) {
	fault.CancelHandshake(t, func(ctx context.Context, addr string) error {
		dialer := tls.Dialer{Config: &tls.Config{MinVersion: tls.VersionTLS12}}
		conn, err := dialer.DialContext(ctx, "tcp", addr)
		if conn != nil {
			testcases.Close(t, conn)
		}
		return err
	})
}

func TestReplyFaults(t *testing.T) {
	for _, phase := range []string{"stall", "truncate"} {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var replies fault.Replies
				left, right := net.Pipe()
				defer testcases.Close(t, right)
				conn := replies.Wrap(left)
				defer testcases.Close(t, conn)
				go func() {
					testcases.WriteString(t, right, "first")
					testcases.WriteString(t, right, "second")
				}()
				var b [16]byte
				if n, err := conn.Read(b[:]); err != nil || string(b[:n]) != "first" {
					t.Fatalf("normal read: %d, %v", n, err)
				}
				if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
					t.Fatal(err)
				}
				var seen <-chan struct{}
				if phase == "stall" {
					seen = replies.Stall()
				} else {
					seen = replies.Truncate()
				}
				data, err := io.ReadAll(conn)
				select {
				case <-seen:
				default:
					t.Fatal("no reply intercepted")
				}
				if phase == "stall" {
					if len(data) != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
						t.Fatalf("stalled read: %q, %v", data, err)
					}
				} else if string(data) != "s" || !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Fatalf("truncated read: %q, %v", data, err)
				}
			})
		})
	}
}
