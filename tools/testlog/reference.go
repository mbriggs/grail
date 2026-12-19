package main

import (
	_ "embed"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Reference counts alone cannot tell whether a specific Campfire workflow
// ran. Require each mapped counterpart, including tests outside required.txt.
//
//go:embed testdata/campfire-reference.txt
var campfireReferences string

func (req *requirements) requireCampfire(browser bool) {
	for line := range strings.SplitSeq(campfireReferences, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] == "#" {
			continue
		}
		// The first column identifies the historical case.
		for _, target := range fields[1:] {
			pkg, name, _ := strings.Cut(target, ".")
			if !browser && browserTest(name) {
				continue
			}
			req.required[testKey{"github.com/mbriggs/grail/" + pkg, name}] = true
		}
	}
}

func browserTest(name string) bool {
	return strings.HasPrefix(name, "TestBrowser") || strings.HasPrefix(name, "TestLiveBrowsers")
}

// Count passing top-level tests that actually used each reference. One
// comparison can need multiple dependencies or consult one several times.
var referenceMinimum = map[string]int{
	"GRAIL_ACTIVE_SUPPORT_LIB": 12,
	"GRAIL_RAILS_ROOT":         152,
	"GRAIL_SOLID_CABLE_ROOT":   1,
	"GRAIL_SOLID_CACHE_ROOT":   3,
	"GRAIL_SOLID_QUEUE_ROOT":   8,
	"GRAIL_PLAYWRIGHT":         71,
}

// These browser tests also use the Rails checkout. Excluding browser
// tests must leave the full set of standalone Rails checks required.
var railsBrowsers = []testKey{
	{"github.com/mbriggs/grail/actioncable", "TestBrowserCableOrigins"},
	{"github.com/mbriggs/grail/actioncable", "TestBrowserStreamRevocation"},
	{"github.com/mbriggs/grail/internal/campfirepg", "TestBrowserRevocationDuringRender"},
	{"github.com/mbriggs/grail/examples/campfire/web", "TestBrowserRoomResubscription"},
	{"github.com/mbriggs/grail/examples/sqlite", "TestBrowserDirectPhoto"},
	{"github.com/mbriggs/grail/examples/sqlite", "TestBrowserGalleryForm"},
	{"github.com/mbriggs/grail/examples/sqlite", "TestBrowserGalleryUpload"},
}

func referenceCounts(browser bool) map[string]int {
	counts := maps.Clone(referenceMinimum)
	if browser {
		counts["GRAIL_RAILS_ROOT"] += len(railsBrowsers)
	} else {
		delete(counts, "GRAIL_PLAYWRIGHT")
	}
	return counts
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
	if c.req.references["GRAIL_PLAYWRIGHT"] > 0 && c.req.references["GRAIL_RAILS_ROOT"] > 0 {
		for _, test := range railsBrowsers {
			for _, name := range []string{"GRAIL_PLAYWRIGHT", "GRAIL_RAILS_ROOT"} {
				if c.comparisons[referenceUse{test, name}] != c.req.repeat {
					fmt.Fprintf(c.out, "testlog: %s.%s missing %s comparison\n", test.Package, test.Test, name)
					failed = true
				}
			}
		}
	}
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
