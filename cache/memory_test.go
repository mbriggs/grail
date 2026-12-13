package cache_test

import (
	"html/template"
	"strings"
	"sync"
	"testing"
	"time"

	"grail/cache"
)

func TestMemory(t *testing.T) {
	t.Parallel()
	c := cache.NewMemory[template.HTML](1000)
	for _, k := range []string{"a", "b", "c", "d"} {
		if !c.Set(k, "x", 0) {
			t.Fatal(k)
		}
	}
	if v, ok := c.Get("a"); !ok || v != "x" {
		t.Fatal(v, ok)
	}
	c.Set("e", "y", 0)
	for _, k := range []string{"b", "c"} {
		if _, ok := c.Get(k); ok {
			t.Fatal(k)
		}
	}
	for _, k := range []string{"a", "d", "e"} {
		if _, ok := c.Get(k); !ok {
			t.Fatal(k)
		}
	}
	if c.Set("a", template.HTML(strings.Repeat("a", 1000)), 0) || c.Delete("a") {
		t.Fatal("oversized replacement")
	}
	c.Set("d", "z", time.Nanosecond)
	time.Sleep(time.Millisecond)
	if _, ok := c.Get("d"); ok {
		t.Fatal("expired hit")
	}
	c.Clear()
	if c.Delete("e") {
		t.Fatal("clear")
	}
	var group sync.WaitGroup
	for range 10 {
		group.Go(func() {
			for range 50 {
				c.Set("a", "a", 0)
				c.Get("a")
				c.Delete("a")
				c.Clear()
			}
		})
	}
	group.Wait()
}
