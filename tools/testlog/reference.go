package testlog

import (
	_ "embed"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Suites derives the runtime obligations from the reviewed contracts.
func Suites() map[string][]string {
	result := map[string][]string{}
	seen := map[testKey]bool{}
	for line := range strings.Lines(contracts) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		for _, field := range fields[1:] {
			role, names, ok := strings.Cut(field, "=")
			if !ok || role == "formal" {
				continue
			}
			for entry := range strings.SplitSeq(names, ",") {
				k := contractTest(fields[0], entry)
				if !seen[k] {
					result[k.Package] = append(result[k.Package], k.Test)
					seen[k] = true
				}
			}
		}
	}
	return result
}

func standalone() string {
	var names []string
	for pkg, tests := range Suites() {
		for _, test := range tests {
			names = append(names, pkg+"."+test)
		}
	}
	return strings.Join(names, " ")
}

// Reference counts alone cannot tell whether a specific Campfire workflow
// ran. Require each mapped counterpart, including tests outside the contract suites.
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

// Browsers lists tests marked for all three browser engines.
func Browsers() ([]string, error) {
	entries, err := inventory()
	if err != nil {
		return nil, err
	}
	var names []string
	for name, entry := range entries {
		if entry.cross {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}

// Keep the reviewed floors independent of edits to the inventory. Only
// these dependencies may excuse skips when absent outside external runs.
var referenceMinimum = map[string]int{
	"GRAIL_ACTIVE_SUPPORT_LIB": 11,
	"GRAIL_RAILS_ROOT":         155,
	"GRAIL_SOLID_CABLE_ROOT":   1,
	"GRAIL_SOLID_CACHE_ROOT":   3,
	"GRAIL_SOLID_QUEUE_ROOT":   7,
	"GRAIL_PLAYWRIGHT":         72,
}

func (req *requirements) requireReferences(browser, cross bool) error {
	entries, err := inventory()
	if err != nil {
		return err
	}
	req.references = make(map[referenceUse]bool)
	for target, entry := range entries {
		if cross && !entry.cross {
			continue
		}
		pkg, name, _ := strings.Cut(target, ".")
		if !browser && browserTest(name) {
			continue
		}
		key := testKey{"github.com/mbriggs/grail/" + pkg, name}
		for _, variable := range entry.uses {
			// TestNewApp also has standalone subtests.
			if !browser && variable == "GRAIL_PLAYWRIGHT" {
				continue
			}
			req.required[key] = true
			req.references[referenceUse{key, variable}] = true
		}
	}
	return nil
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
	if c.req.references == nil {
		return nil
	}
	counts := map[string]int{}
	var failures []string
	for use := range c.req.references {
		if n := c.comparisons[use]; n != c.req.repeat {
			failures = append(failures, fmt.Sprintf("%s.%s exercised %s %d times, expected %d",
				use.Package, use.Test, use.variable, n, c.req.repeat))
			continue
		}
		counts[use.variable]++
	}
	for use := range c.comparisons {
		if !c.req.references[use] {
			failures = append(failures, fmt.Sprintf("%s.%s exercised %s but is missing from the source inventory",
				use.Package, use.Test, use.variable))
		}
	}
	slices.Sort(failures)
	for _, failure := range failures {
		c.report("testlog: %s\n", failure)
	}
	for _, name := range slices.Sorted(maps.Keys(counts)) {
		c.report("%s exercised by %d tests per run\n", name, counts[name])
	}
	if len(failures) > 0 {
		return fmt.Errorf("testlog: missing live comparisons or stale reference inventory")
	}
	return nil
}
