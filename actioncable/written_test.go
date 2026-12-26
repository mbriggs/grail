package actioncable

import (
	"context"
	"testing"
)

// The client can answer a message, by unsubscribing, before the producer hears that it
// was written. A producer told otherwise would send it again.
func TestWrittenBeforeCancel(t *testing.T) {
	t.Parallel()
	for i := range 20000 {
		source, cancel := context.WithCancel(t.Context())
		out, sent := make(chan event), make(chan error, 1)
		go func() {
			//nolint:errcheck // The stream returns what send reported.
			_ = (&subscription{}).run(source, func(ctx context.Context, send Transmit) error {
				sent <- send(ctx, "message")
				return nil
			}, out)
		}()
		e := <-out
		e.written <- nil
		cancel()
		if err := <-sent; err != nil {
			t.Fatalf("send %d reported %v for a written message", i, err)
		}
	}
}
