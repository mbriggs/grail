package testlog

import (
	_ "embed"
	"strings"
)

const modulePrefix = "github.com/mbriggs/grail/"

//go:embed contracts.txt
var contracts string

// Counting passing parents cannot detect removal of a database branch.
// The two subtests must complete within each individual run of the parent.
type engineCounts struct{ postgres, sqlite int }

func pairedSuites(required map[testKey]bool) map[testKey]engineCounts {
	result := map[testKey]engineCounts{}
	for line := range strings.Lines(contracts) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		for _, field := range fields[1:] {
			names, ok := strings.CutPrefix(field, "parity=")
			if !ok {
				continue
			}
			for name := range strings.SplitSeq(names, ",") {
				test := contractTest(fields[0], name)
				if required[test] {
					result[test] = engineCounts{}
				}
			}
		}
	}
	return result
}

func contractTest(pkg, entry string) testKey {
	owner, name, qualified := strings.Cut(entry, ".")
	if qualified {
		return testKey{modulePrefix + owner, name}
	}
	return testKey{modulePrefix + pkg, entry}
}

func (c *checker) observeEngine(key testKey) {
	root := key.root()
	counts, paired := c.pairs[root]
	if !paired {
		return
	}
	switch strings.ToLower(strings.TrimPrefix(key.Test, root.Test)) {
	case "/postgres":
		counts.postgres++
	case "/sqlite":
		counts.sqlite++
	case "":
		if counts.postgres != 1 || counts.sqlite != 1 {
			c.report("%s.%s passed without a matching engine pair (Postgres=%d SQLite=%d)\n", root.Package, root.Test, counts.postgres, counts.sqlite)
			c.failed++
		}
		counts = engineCounts{}
	}
	c.pairs[root] = counts
}
