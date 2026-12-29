package actioncable

import (
	"errors"
	"net/http"
	"testing"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestEngineBoundary(t *testing.T) {
	s := Server{Connect: func(*http.Request) (Connection, error) { return Connection{}, nil }, Heartbeat: -1}
	if !errors.Is(s.Check(), ErrConfiguration) {
		t.Fatal("negative heartbeat")
	}
	s.Heartbeat = 0
	if err := s.Check(); err != nil {
		t.Fatal(err)
	}
	s.Listener = &cable.Listener{} // It has no source.
	if !errors.Is(s.Check(), ErrConfiguration) {
		t.Fatal("a listener that can't work")
	}
	if handoff(handoff(0, true), false) != 2 {
		t.Fatal("handoff lost")
	}
	testcases.PanicsAs[assert.Violation](t, func() { handoff(1, true) })
}
