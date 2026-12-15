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
		noSkips      bool
		allowed      bool
	}{
		{"set GRAIL_RAILS_ROOT for live comparison", "", false, true},
		{"set GRAIL_RAILS_ROOT for live comparison", "/configured", false, false},
		{"set GRAIL_RAILS_ROOT for live comparison", "", true, false},
		{"requires Node with WebSocket", "", false, true},
		{"requires Node with WebSocket", "/configured", false, false},
		{"set GRAIL_TEST_URL", "", false, false},
		{"temporarily disabled", "", false, false},
	} {
		events := fmt.Sprintf(`{"Action":"output","Package":"p","Test":"TestA","Output":%q}
{"Action":"output","Package":"p","Test":"TestB","Output":"unrelated"}
{"Action":"output","Package":"p","Test":"TestA","Output":"cleanup ran"}
{"Action":"output","Package":"p","Test":"TestA","Output":"--- SKIP: TestA"}
{"Action":"skip","Package":"p","Test":"TestA"}
{"Action":"pass","Package":"p"}`, tc.reason)
		var log bytes.Buffer
		err := checkWith(strings.NewReader(events), &log, func(string) string { return tc.root }, requirements{repeat: 1, noSkips: tc.noSkips})
		if (err == nil) != tc.allowed || !strings.Contains(log.String(), tc.reason) {
			t.Fatal(tc, log.String(), err)
		}
	}
}

func TestRequirements(t *testing.T) {
	req, err := parseRequirements("p.TestAlpha p.TestBeta", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseRequirements("p.TestAlpha=0", 1); err == nil {
		t.Fatal("accepted obsolete case count")
	}
	if _, err := parseRequirements("p.TestAlpha", 0); err == nil {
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

	// Repeated runs scale required test counts.
	reqRepeat, err := parseRequirements("p.TestAlpha", 2)
	if err != nil {
		t.Fatal(err)
	}
	repeatEvents := okEvents + "\n" + okEvents
	log.Reset()
	if err := checkWith(strings.NewReader(repeatEvents), &log, func(string) string { return "" }, reqRepeat); err != nil {
		t.Fatal(err, log.String())
	}
	if !strings.Contains(log.String(), "1 required tests passed per run, 2 run(s)") {
		t.Fatal("missing repeat summary:", log.String())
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

func TestShuffleAttributionAndFailures(t *testing.T) {
	// Interleaved parallel packages keep their own shuffle seeds.
	stream := `{"Action":"output","Package":"grail/a","Output":"-test.shuffle 111\n"}
{"Action":"output","Package":"grail/b","Output":"-test.shuffle 222\n"}
{"Action":"output","Package":"grail/a","Output":"PASS\n"}
{"Action":"output","Package":"grail/a","Output":"coverage: 10.0% of statements\n"}
{"Action":"output","Package":"grail/a","Output":"ok  \tgrail/a\t0.1s\tcoverage: 10.0% of statements\n"}
{"Action":"pass","Package":"grail/a"}
{"Action":"output","Package":"grail/b","Output":"ok  \tgrail/b\t0.2s\n"}
{"Action":"pass","Package":"grail/b"}`
	var log bytes.Buffer
	if err := check(strings.NewReader(stream), &log, func(string) string { return "" }); err != nil {
		t.Fatal(err, log.String())
	}
	got := log.String()
	if !strings.Contains(got, "ok  \tgrail/a\t0.1s\tcoverage: 10.0% of statements\tshuffle=111\n") ||
		!strings.Contains(got, "ok  \tgrail/b\t0.2s\tshuffle=222\n") ||
		strings.Contains(got, "-test.shuffle") || strings.Contains(got, "\nPASS\n") {
		t.Fatalf("unexpected log:\n%s", got)
	}

	// Failing tests print buffered diagnostics along with the package's shuffle seed.
	failStream := `{"Action":"output","Package":"grail/a","Output":"-test.shuffle 333\n"}
{"Action":"output","Package":"grail/a","Test":"TestBad","Output":"    bad_test.go:12: boom\n"}
{"Action":"fail","Package":"grail/a","Test":"TestBad"}
{"Action":"output","Package":"grail/a","Output":"FAIL\tgrail/a\t0.1s\n"}
{"Action":"fail","Package":"grail/a"}`
	log.Reset()
	if err := check(strings.NewReader(failStream), &log, func(string) string { return "" }); err == nil {
		t.Fatal("accepted failing test")
	}
	if got := log.String(); !strings.Contains(got, "FAIL grail/a.TestBad (shuffle=333)") ||
		!strings.Contains(got, "bad_test.go:12: boom") ||
		!strings.Contains(got, "FAIL\tgrail/a\t0.1s\tshuffle=333") {
		t.Fatalf("missing failure diagnostics:\n%s", got)
	}

	// Build errors surface compiler output and fail.
	buildStream := `{"Action":"build-output","Output":"./broken.go:4:2: undefined: missing\n"}
{"Action":"build-fail"}`
	log.Reset()
	if err := check(strings.NewReader(buildStream), &log, func(string) string { return "" }); err == nil || !strings.Contains(log.String(), "undefined: missing") {
		t.Fatalf("expected build failure: err=%v log=%s", err, log.String())
	}
}

func TestIncompleteStreams(t *testing.T) {
	const prefix = `{"Action":"start","Package":"a"}
{"Action":"start","Package":"b"}
{"Action":"pass","Package":"a"}
`
	const running = `{"Action":"run","Package":"b","Test":"TestRead"}
{"Action":"output","Package":"b","Test":"TestRead","Output":"panic: read failed\n"}
`
	for _, tc := range []struct{ name, tail, want string }{
		{"package truncated", "", "b"},
		{"test truncated", running, "b.TestRead"},
		{"package panic", running + `{"Action":"fail","Package":"b"}`, "panic: read failed"},
		{"missing test result", running + `{"Action":"pass","Package":"b"}`, "b.TestRead"},
		{"completed", running + `{"Action":"pass","Package":"b","Test":"TestRead"}
{"Action":"pass","Package":"b"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := check(strings.NewReader(prefix+tc.tail), &out, func(string) string { return "" })
			if (err == nil) != (tc.want == "") || !strings.Contains(out.String(), tc.want) || tc.want == "" && out.Len() != 0 {
				t.Fatalf("err=%v output=%q", err, out.String())
			}
		})
	}
}

func TestQualifiedRequirements(t *testing.T) {
	for _, spec := range []string{"Alpha", "a.Test", "a.TestA a.TestA"} {
		if _, err := parseRequirements(spec, 1); err == nil {
			t.Fatal("accepted", spec)
		}
	}
	const a = `{"Action":"pass","Package":"example.org/a","Test":"TestRead/one"}
{"Action":"pass","Package":"example.org/a","Test":"TestRead"}
{"Action":"pass","Package":"example.org/a"}
`
	const b = `{"Action":"pass","Package":"b","Test":"TestRead/one/sub"}
{"Action":"pass","Package":"b","Test":"TestRead/one"}
{"Action":"pass","Package":"b","Test":"TestRead/two"}
{"Action":"pass","Package":"b","Test":"TestRead"}
{"Action":"pass","Package":"b"}
`
	for _, tc := range []struct{ spec, events, want string }{
		{"example.org/a.TestRead b.TestRead", a + b, ""},
		{"example.org/a.TestRead", a + b, ""},
		{"example.org/a.TestRead", b, "example.org/a.TestRead passed 0"},
	} {
		req, err := parseRequirements(tc.spec, 1)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err = checkWith(strings.NewReader(tc.events), &out, func(string) string { return "" }, req)
		if (err == nil) != (tc.want == "") || !strings.Contains(out.String(), tc.want) {
			t.Errorf("%s: %v %s", tc.spec, err, out.String())
		}
	}
}

func TestPackageSkips(t *testing.T) {
	const events = `{"Action":"pass","Package":"a"}
{"Action":"start","Package":"b"}
%s
{"Action":"skip","Package":"b"}`
	for _, empty := range []bool{true, false} {
		line := ""
		if empty {
			line = `{"Action":"output","Package":"b","Output":"?   \tb\t[no test files]\n"}`
		}
		for _, strict := range []bool{false, true} {
			var out bytes.Buffer
			err := checkWith(strings.NewReader(fmt.Sprintf(events, line)), &out, func(string) string { return "" }, requirements{noSkips: strict})
			if (err == nil) != empty || (!empty && !strings.Contains(out.String(), "SKIP b")) {
				t.Fatalf("strict=%t empty=%t: %v %s", strict, empty, err, out.String())
			}
		}
	}
}

func TestFuzzDiscovery(t *testing.T) {
	in := `{"Action":"start","Package":"grail/a"}
{"Action":"output","Package":"grail/b","Output":"FuzzΔ_1\n"}
{"Action":"output","Package":"grail/a","Output":"Fuzz is disabled\n"}
{"Action":"output","Package":"grail/a","Output":"FuzzAlpha\n"}
{"Action":"output","Package":"grail/a","Test":"TestA","Output":"FuzzLie\n"}
{"Action":"output","Package":"grail/b","Output":"FuzzAlpha\n"}
{"Action":"output","Package":"grail/a","Output":"ok grail/a"}`
	var out bytes.Buffer
	err := listFuzz(strings.NewReader(in), &out)
	if err != nil || out.String() != "grail/b\tFuzzΔ_1\ngrail/a\tFuzzAlpha\ngrail/b\tFuzzAlpha\n" {
		t.Fatalf("targets %q, %v", out.String(), err)
	}
	if err := listFuzz(strings.NewReader(in+"{"), &out); err == nil {
		t.Fatal("accepted malformed listing")
	}
}
