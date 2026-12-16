package cable

import (
	"testing"
	"testing/synctest"
)

func TestCoalescingAndReconnect(t *testing.T) {
	var h Hub
	first, stop := h.Subscribe("a", "b")
	other, done := h.Subscribe("b")
	defer done()
	h.signal("a")
	h.signal("a")
	if len(first) != 1 || len(other) != 0 {
		t.Fatal("unexpected delivery")
	}
	<-first
	h.signal("")
	if len(first) != 1 || len(other) != 1 {
		t.Fatal("missed reconnect")
	}
	<-first
	stop()
	h.signal("b")
	if len(first) != 0 {
		t.Fatal("sent after unsubscribe")
	}
}

// A waiting receiver accepts the first send directly, leaving room in
// its channel for an erroneous second refresh from another topic.
func TestWaitingReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var h Hub
		notices, stop := h.Subscribe("a", "b")
		defer stop()
		go func() { <-notices }()
		synctest.Wait()
		h.connected()
		synctest.Wait()
		if len(notices) != 0 {
			t.Fatal("duplicate refresh for one subscription")
		}
		h.signal("b")
		if len(notices) != 1 {
			t.Fatal("missed next publication")
		}
	})
}
