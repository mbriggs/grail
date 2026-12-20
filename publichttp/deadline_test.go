package publichttp

import (
	"errors"
	"net"
	"testing"
	"time"
)

func TestTimedConnPreservesCancellationDeadline(t *testing.T) {
	for _, write := range []bool{false, true} {
		a, b := net.Pipe()
		c := &timedConn{Conn: a, timeout: time.Hour}
		set := c.SetReadDeadline
		if write {
			set = c.SetWriteDeadline
		}
		if err := set(time.Now().Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			var err error
			if write {
				_, err = c.Write([]byte("x"))
			} else {
				_, err = c.Read(make([]byte, 1))
			}
			done <- err
		}()
		select {
		case err := <-done:
			if e, ok := errors.AsType[net.Error](err); !ok || !e.Timeout() {
				t.Fatalf("expected timeout: %v", err)
			}
		case <-time.After(time.Second):
			_ = a.Close()
			_ = b.Close()
			t.Fatal("cancellation deadline overwritten")
		}
		if err := errors.Join(a.Close(), b.Close()); err != nil {
			t.Fatal(err)
		}
	}
}
