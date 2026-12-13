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

func TestRequirements(t *testing.T) {
	req, err := parseRequirements("Alpha Beta", "Alpha=2", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseRequirements("Alpha", "Alpha=0", 1); err == nil {
		t.Fatal("accepted zero case count")
	}
	if _, err := parseRequirements("Alpha", "", 0); err == nil {
		t.Fatal("accepted zero repeat")
	}

	okEvents := `{"Action":"pass","Package":"p","Test":"TestAlpha/group/one"}
{"Action":"pass","Package":"p","Test":"TestAlpha/group/two"}
{"Action":"pass","Package":"p","Test":"TestAlpha/group"}
{"Action":"pass","Package":"p","Test":"TestAlpha"}
{"Action":"pass","Package":"p","Test":"TestBeta"}
{"Action":"pass","Package":"p"}`
	var log bytes.Buffer
	if err := checkWith(strings.NewReader(okEvents), &log, func(string) string { return "" }, req); err != nil {
		t.Fatal(err, log.String())
	}
	if !strings.Contains(log.String(), "2 required tests passed per run, 1 run(s)") {
		t.Fatal("missing summary:", log.String())
	}

	// Missing required test fails.
	missingEvents := `{"Action":"pass","Package":"p","Test":"TestAlpha/one"}
{"Action":"pass","Package":"p","Test":"TestAlpha/two"}
{"Action":"pass","Package":"p","Test":"TestAlpha"}
{"Action":"pass","Package":"p"}`
	log.Reset()
	if err := checkWith(strings.NewReader(missingEvents), &log, func(string) string { return "" }, req); err == nil || !strings.Contains(log.String(), "TestBeta passed 0 times, expected 1") {
		t.Fatalf("expected missing required test failure: err=%v log=%s", err, log.String())
	}

	// Wrong leaf case count fails.
	shortCases := `{"Action":"pass","Package":"p","Test":"TestAlpha/one"}
{"Action":"pass","Package":"p","Test":"TestAlpha"}
{"Action":"pass","Package":"p","Test":"TestBeta"}
{"Action":"pass","Package":"p"}`
	log.Reset()
	if err := checkWith(strings.NewReader(shortCases), &log, func(string) string { return "" }, req); err == nil || !strings.Contains(log.String(), "TestAlpha ran 1 cases, expected 2") {
		t.Fatalf("expected case count failure: err=%v log=%s", err, log.String())
	}

	// Skipping a required test fails even with an optional skip message.
	skippedRequired := `{"Action":"output","Package":"p","Test":"TestBeta/sub","Output":"set GRAIL_RAILS_ROOT for live comparison"}
{"Action":"skip","Package":"p","Test":"TestBeta/sub"}
{"Action":"pass","Package":"p","Test":"TestAlpha/one"}
{"Action":"pass","Package":"p","Test":"TestAlpha/two"}
{"Action":"pass","Package":"p","Test":"TestAlpha"}
{"Action":"pass","Package":"p","Test":"TestBeta"}
{"Action":"pass","Package":"p"}`
	log.Reset()
	if err := checkWith(strings.NewReader(skippedRequired), &log, func(string) string { return "" }, req); err == nil {
		t.Fatal("allowed skipped required subtest")
	}
}
