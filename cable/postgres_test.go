package cable

import "testing"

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
