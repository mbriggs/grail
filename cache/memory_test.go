package cache_test

import (
	"html/template"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/testcases"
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
	// #nosec G203 -- This fixed string exercises the byte limit for a named string type.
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
		reads := append(slices.Clone(keys), "") // Also exercise eviction without a read.
		for mask := range 16 {
			for read, key := range reads {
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
				if key != "" {
					if _, ok := c.Get(key); !ok {
						t.Fatal(read)
					}
					if mask&(1<<read) == 0 {
						live = append(live, key)
					}
				}
				time.Sleep(time.Minute)
				if !c.Set("e", "e", time.Hour) {
					t.Fatal("new entry rejected")
				}
				want := append(live[max(0, len(live)-2):], "e") //nolint:gocritic // The test builds a separate variant of the input.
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

func TestMemoryDeleteMatched(t *testing.T) {
	t.Parallel()
	// Four one-byte keys and values, each with a one-byte revision.
	c := cache.NewMemory[string](4 * 243)
	old, next := c.WithVersion("1"), c.WithVersion("2")
	for _, k := range []string{"a", "b", "c", "d"} {
		if !old.Set(k, k, 0) {
			t.Fatal(k)
		}
	}
	old.Get("a") // c is now the oldest survivor.
	if n := next.DeleteMatched(func(key string) bool { return key == "b" }); n != 1 {
		t.Fatal(n)
	}
	next.Set("e", "e", 0)
	// Removing b must free exactly enough room for e and preserve c as oldest.
	for _, k := range []string{"a", "e"} {
		if v, ok := c.Get(k); !ok || v != k {
			t.Fatal(k, v, ok)
		}
	}
	next.Set("f", "f", 0)
	if _, ok := c.Get("c"); ok {
		t.Fatal("wrong eviction order")
	}
	if _, ok := c.Get("a"); !ok {
		t.Fatal("evicted recently read entry")
	}
	if n := c.DeleteMatched(func(string) bool { return true }); n != 3 {
		t.Fatal("wrong remaining budget", n)
	}

	old.Set("x", "1", 0)
	synctest.Test(t, func(t *testing.T) {
		started, done := make(chan struct{}), make(chan int, 1)
		resume := make(chan struct{})
		go func() {
			done <- old.DeleteMatched(func(k string) bool {
				close(started)
				<-resume
				return true
			})
		}()
		<-started
		next.Set("x", "2", 0)
		next.Set("y", "2", 0)
		close(resume)
		if n := <-done; n != 0 {
			t.Fatal("deleted later write", n)
		}
		for _, k := range []string{"x", "y"} {
			if v, ok := next.Get(k); !ok || v != "2" {
				t.Fatal(k, v, ok)
			}
		}
	})
}

func TestLiveRailsDeleteMatched(t *testing.T) {
	t.Parallel()
	lib := testcases.Reference(t, "GRAIL_ACTIVE_SUPPORT_LIB")
	out, err := testcases.Ruby(t.Context(), "-I"+lib, "-e", `
require "active_support"
require "active_support/cache"
require "active_support/cache/memory_store"
c=ActiveSupport::Cache::MemoryStore.new(namespace: "foo")
keys=%w[foo fu foo/bar fu/baz FOOD bar/foo]
[/oo/, /^fo/, /OO/i].each do |pattern|
 keys.each { |k| c.write(k,k,version:"1") }
 c.delete_matched(pattern, version:"2")
 puts keys.select { |k| c.exist?(k) }.join(",")
end
`).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	keys := strings.Fields("foo fu foo/bar fu/baz FOOD bar/foo")
	c := cache.NewMemory[string](4096)
	var trace []string
	for _, pattern := range []string{"oo", "^fo", "(?i)OO"} {
		for _, k := range keys {
			c.WithVersion("1").Set(k, k, 0)
		}
		c.WithVersion("2").DeleteMatched(regexp.MustCompile(pattern).MatchString)
		var survivors []string
		for _, k := range keys {
			if _, ok := c.Get(k); ok {
				survivors = append(survivors, k)
			}
		}
		trace = append(trace, strings.Join(survivors, ","))
	}
	if got := strings.Join(trace, "\n"); got != strings.TrimSpace(string(out)) {
		t.Fatalf("%q want %q", got, out)
	}
}
