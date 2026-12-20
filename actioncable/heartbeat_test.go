package actioncable

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
)

func TestSessionCheckInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		conn := Connection{CheckInterval: time.Minute, Check: func(context.Context) error {
			calls++
			if calls == 2 {
				return ErrUnauthorized
			}
			return nil
		}}
		last := time.Now()
		for beat := 1; beat <= 40; beat++ {
			time.Sleep(3 * time.Second)
			var want error
			if beat == 40 {
				want = ErrUnauthorized
			}
			if err := conn.checkSession(t.Context(), &last); !errtree.Exact(err, want) || calls != beat/20 {
				t.Fatalf("beat %d: %d checks, error %v", beat, calls, err)
			}
		}
	})
}
