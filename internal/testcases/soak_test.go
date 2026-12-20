//go:build soak

package testcases

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestSoakRound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fault := errors.New("upload failed")
		complete := SoakTask{Name: "products", Run: func(context.Context, string) error { return nil }}
		failure := SoakTask{Name: "avatar", Run: func(context.Context, string) error { return fault }}
		release := make(chan struct{})
		defer close(release)
		blocked := SoakTask{Name: "socket", Run: func(context.Context, string) error {
			<-release
			return nil
		}}
		var warning string
		var warnedAt time.Time
		slow := func(names string) { warning = names; warnedAt = time.Now() }
		if err := soakRound(t.Context(), "", []SoakTask{complete}, slow); err != nil || warning != "" {
			t.Fatalf("successful round: %v, warning %q", err, warning)
		}
		start := time.Now()
		err := soakRound(t.Context(), "", []SoakTask{complete, failure, blocked}, slow)
		if warning != "socket" || warnedAt.Sub(start) != 4*time.Second {
			t.Fatalf("warning %q after %s", warning, warnedAt.Sub(start))
		}
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, fault) ||
			!strings.Contains(err.Error(), "avatar: upload failed") || !strings.Contains(err.Error(), "waiting for socket") {
			t.Fatalf("warning %q, error %v", warning, err)
		}
		if elapsed := time.Since(start); elapsed != 5*time.Second {
			t.Fatalf("deadline after %s", elapsed)
		}
	})
}
