package publichttp

import (
	"net"
	"testing"
	"time"
)

func TestTimedConnPreservesCancellationDeadline(t *testing.T) {
	for _, write := range []bool{false, true} {
		a, b := net.Pipe()
		c := &timedConn{Conn: a, timeout: time.Hour}
		if err := c.SetDeadline(time.Now().Add(-time.Second)); err != nil {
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
			if e, ok := err.(net.Error); !ok || !e.Timeout() {
				t.Fatalf("expected timeout: %v", err)
			}
		case <-time.After(time.Second):
			a.Close()
			b.Close()
			t.Fatal("cancellation deadline overwritten")
		}
		a.Close()
		b.Close()
	}
}
