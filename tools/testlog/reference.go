package main

import (
	"fmt"
	"maps"
	"slices"
)

// Count passing top-level tests that actually used each reference. One
// comparison can need multiple dependencies or consult one several times.
var referenceMinimum = map[string]int{
	"GRAIL_ACTIVE_SUPPORT_LIB": 9,
	"GRAIL_RAILS_ROOT":         116,
	"GRAIL_SOLID_CABLE_ROOT":   1,
	"GRAIL_SOLID_CACHE_ROOT":   3,
	"GRAIL_SOLID_QUEUE_ROOT":   5,
	"GRAIL_PLAYWRIGHT":         36,
}

type referenceUse struct {
	testKey
	variable string
}

func (c *checker) attribute(e testEvent) {
	if e.Test == "" {
		return
	}
	switch e.Key {
	case "grail.missing":
		c.missing[e.testKey] = e.Value
	case "grail.reference":
		root := e.root()
		if c.live[root] == nil {
			c.live[root] = make(map[string]bool)
		}
		c.live[root][e.Value] = true
	}
}

func (c *checker) checkReferences() error {
	counts := map[string]int{}
	for use, n := range c.comparisons {
		if n == c.req.repeat {
			counts[use.variable]++
		}
	}
	failed := false
	for _, name := range slices.Sorted(maps.Keys(c.req.references)) {
		want := c.req.references[name]
		if counts[name] < want {
			fmt.Fprintf(c.out, "testlog: %s exercised by %d tests, expected at least %d per run\n", name, counts[name], want)
			failed = true
			continue
		}
		fmt.Fprintf(c.out, "%s exercised by %d tests per run\n", name, counts[name])
	}
	if failed {
		return fmt.Errorf("testlog: missing live comparisons")
	}
	return nil
}
