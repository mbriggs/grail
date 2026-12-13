package actioncable

import (
	"errors"
	"fmt"
	"testing"
)

func TestTerminalDisconnectWins(t *testing.T) {
	for _, terminal := range []error{ErrUnauthorized, errInvalid, errStop, errStreamPanic} {
		for _, retry := range []error{errRemote, errRestart} {
			wrapped := fmt.Errorf("channel: %w", terminal)
			for _, got := range []error{disconnectCause(wrapped, retry), disconnectCause(retry, wrapped)} {
				if !errors.Is(got, terminal) {
					t.Fatalf("lost %v to %v", terminal, got)
				}
			}
		}
	}
}
