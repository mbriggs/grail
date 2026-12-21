package memory

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/testcases"
)

func TestEvictionAccounting(t *testing.T) {
	m := newMemoryState[string](1024)
	m.put(&entry[string]{size: 256})
	m.used = -1
	testcases.PanicsAs[assert.Violation](t, func() { m.put(&entry[string]{size: 256}) })
}
func TestMemoryDeleteMatchedExpiredAndNil(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New[string](4096)
		m.Set("expired", "x", time.Second)
		m.Set("live", "y", 0)
		time.Sleep(2 * time.Second)
		if n := m.DeleteMatched(nil); n != 0 {
			t.Fatal(n)
		}
		if n := m.DeleteMatched(func(string) bool { return true }); n != 1 {
			t.Fatal(n)
		}
	})
}
