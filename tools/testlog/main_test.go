package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestSkipPolicy(t *testing.T) {
	for _, tc := range []struct {
		reason, root string
		allowed      bool
	}{
		{"set GRAIL_RAILS_ROOT for live comparison", "", true},
		{"set GRAIL_RAILS_ROOT for live comparison", "/configured", false},
		{"set GRAIL_TEST_URL", "", false},
		{"temporarily disabled", "", false},
	} {
		events := fmt.Sprintf(`{"Action":"output","Package":"p","Test":"TestA","Output":%q}
{"Action":"output","Package":"p","Test":"TestB","Output":"unrelated"}
{"Action":"output","Package":"p","Test":"TestA","Output":"--- SKIP: TestA"}
{"Action":"skip","Package":"p","Test":"TestA"}
{"Action":"pass","Package":"p"}`, tc.reason)
		var log bytes.Buffer
		err := check(strings.NewReader(events), &log, func(string) string { return tc.root })
		if (err == nil) != tc.allowed || !strings.Contains(log.String(), tc.reason) {
			t.Fatal(tc, log.String(), err)
		}
	}
}
