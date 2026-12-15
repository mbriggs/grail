package cache_test

import (
	"html/template"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/cache"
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

// Four equally sized entries fit. Inserting the fifth prunes to three.
// Compute survivors from access order and liveness independently of the LRU.
func TestMemoryPrune(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		keys := []string{"a", "b", "c", "d"}
		for mask := range 16 {
			for read := -1; read < len(keys); read++ {
				c := cache.NewMemory[string](1000)
				var live []string
				for i, k := range keys {
					ttl := time.Minute
					if mask&(1<<i) == 0 {
						ttl = time.Hour
						if read != i {
							live = append(live, k)
						}
					}
					if !c.Set(k, k, ttl) {
						t.Fatal(k)
					}
				}
				if read >= 0 {
					if _, ok := c.Get(keys[read]); !ok {
						t.Fatal(read)
					}
					if mask&(1<<read) == 0 {
						live = append(live, keys[read])
					}
				}
				time.Sleep(time.Minute)
				if !c.Set("e", "e", time.Hour) {
					t.Fatal("new entry rejected")
				}
				want := append(live[max(0, len(live)-2):], "e")
				for _, k := range []string{"a", "b", "c", "d", "e"} {
					v, hit := c.Get(k)
					if hit != slices.Contains(want, k) || hit && v != k {
						t.Fatalf("expired=%04b read=%d key=%s hit=%t want survivors %v", mask, read, k, hit, want)
					}
				}
			}
		}
	})
}

func TestMemorySuccessiveExpiries(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := cache.NewMemory[string](1000)
		c.Set("a", "a", 0)
		c.Set("b", "b", 0)
		c.Set("c", "c", 2*time.Minute)
		c.Set("d", "d", time.Minute)
		time.Sleep(time.Minute)
		c.Set("e", "e", 0)
		if _, ok := c.Get("c"); !ok {
			t.Fatal("second deadline has not passed")
		}
		c.Set("f", "f", 0)
		time.Sleep(time.Minute)
		c.Set("g", "g", 0)
		if _, ok := c.Get("e"); !ok {
			t.Fatal("second sweep evicted e while c had expired")
		}
	})
}

func TestMemoryInvalidTTL(t *testing.T) {
	base := cache.NewMemory[string](1000)
	one := base.WithVersion("one")
	if !one.Set("a", "original", 0) || base.WithVersion("two").Set("a", "invalid", -time.Second) {
		t.Fatal("unexpected write result")
	}
	if got, ok := one.Get("a"); !ok || got != "original" {
		t.Fatal("invalid write removed prior value")
	}
}
