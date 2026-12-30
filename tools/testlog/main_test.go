package testlog

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestSkipPolicy(t *testing.T) {
	for _, tc := range []struct {
		key, variable, root string
		noSkips, allowed    bool
	}{
		{"grail.missing", "GRAIL_RAILS_ROOT", "", false, true},
		{"grail.missing", "GRAIL_RAILS_ROOT", "/configured", false, false},
		{"grail.missing", "GRAIL_RAILS_ROOT", "", true, false},
		{"grail.reference", "GRAIL_RAILS_ROOT", "", false, false},
		{"grail.missing", "GRAIL_TEST_URL", "", false, false},
		{"grail.missing", "GRAIL_RAILS_ROOT and GRAIL_TEST_URL", "", false, false},
		{"", "", "", false, false},
	} {
		events := fmt.Sprintf(`{"Action":"output","Package":"p","Test":"TestA","Output":"set GRAIL_RAILS_ROOT for an earlier run"}
{"Action":"attr","Package":"p","Test":"TestB","Key":"grail.missing","Value":"GRAIL_RAILS_ROOT"}
{"Action":"attr","Package":"p","Test":"TestA","Key":%q,"Value":%q}
{"Action":"output","Package":"p","Test":"TestA","Output":"requires Node with WebSocket"}
{"Action":"output","Package":"p","Test":"TestA","Output":"cleanup ran"}
{"Action":"skip","Package":"p","Test":"TestA"}
{"Action":"pass","Package":"p"}`, tc.key, tc.variable)
		var log bytes.Buffer
		err := checkWith(strings.NewReader(events), &log, func(string) string { return tc.root }, requirements{repeat: 1, noSkips: tc.noSkips})
		if (err == nil) != tc.allowed || !strings.Contains(log.String(), "SKIP p.TestA") || !tc.allowed && !strings.Contains(log.String(), "cleanup ran") {
			t.Fatal(tc, log.String(), err)
		}
	}
}

func TestReferenceCounts(t *testing.T) {
	t.Run("browser dependencies", checkBrowserReferences)
	t.Run("named Campfire comparisons", func(t *testing.T) {
		req := requirements{required: make(map[testKey]bool)}
		standalone := testKey{"github.com/mbriggs/grail/examples/campfire/web", "TestCachedShortcode"}
		browser := testKey{"github.com/mbriggs/grail/actioncable", "TestBrowsersStreamRevocation"}
		req.requireCampfire(false)
		if !req.required[standalone] || req.required[browser] {
			t.Fatal("wrong standalone comparisons")
		}
		req.requireCampfire(true)
		if !req.required[standalone] || !req.required[browser] {
			t.Fatal("missing browser or standalone comparison")
		}
	})
	const run = `{"Action":"attr","Package":"p","Test":"TestA/sub","Key":"grail.reference","Value":"GRAIL_RAILS_ROOT"}
{"Action":"attr","Package":"p","Test":"TestA","Key":"grail.reference","Value":"GRAIL_RAILS_ROOT"}
{"Action":"pass","Package":"p","Test":"TestA/sub"}
{"Action":"pass","Package":"p","Test":"TestA"}
{"Action":"pass","Package":"p"}
`
	other := strings.ReplaceAll(run, `"Package":"p"`, `"Package":"q"`)
	req := requirements{repeat: 2, references: map[referenceUse]bool{
		{testKey{"p", "TestA"}, "GRAIL_RAILS_ROOT"}: true,
		{testKey{"q", "TestA"}, "GRAIL_RAILS_ROOT"}: true,
	}}
	for _, tc := range []struct {
		stream string
		ok     bool
	}{
		{run + run + other + other, true},
		{run + run + strings.ReplaceAll(other+other, "TestA", "TestB"), false},
		{run + run + other + other + strings.ReplaceAll(other, "TestA", "TestB"), false},
		{run + run, false},
		{run + run + other, false},
		{run + run + other + strings.ReplaceAll(other, "grail.reference", "unrelated"), false},
		{run + run + other + strings.ReplaceAll(other, "GRAIL_RAILS_ROOT", "GRAIL_PLAYWRIGHT"), false},
	} {
		var log bytes.Buffer
		err := checkWith(strings.NewReader(tc.stream), &log, func(string) string { return "/installed" }, req)
		if (err == nil) != tc.ok {
			t.Fatal(log.String(), err)
		}
	}
}

func TestRequirements(t *testing.T) {
	req, parseErr := parseRequirements("p.TestAlpha p.TestBeta", 1)
	if parseErr != nil {
		t.Fatal(parseErr)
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
	skippedRequired := `{"Action":"attr","Package":"p","Test":"TestBeta/sub","Key":"grail.missing","Value":"GRAIL_RAILS_ROOT"}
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
	t.Run("mutation count", func(t *testing.T) {
		const warmup = "fuzz: elapsed: 0s, gathering baseline coverage: 15/15 completed, now fuzzing with 1 workers\n"
		const calls = "fuzz: elapsed: 1s, execs: 15 (15/sec), new interesting: 0 (total: 15)\n"
		const more = "fuzz: elapsed: 5s, execs: 28 (3/sec)\n"
		for _, input := range []string{warmup, more, warmup + calls, warmup + warmup + more, strings.Replace(warmup, "15/", "14/", 1) + more} {
			if err := countFuzz(strings.NewReader(input), io.Discard); err == nil {
				t.Errorf("accepted incomplete run %q", input)
			}
		}
		var out bytes.Buffer
		if code := Run([]string{"-fuzz-count"}, strings.NewReader(warmup+calls+more), &out, io.Discard); code != 0 || out.String() != "13\n" {
			t.Fatalf("expected 13 mutations, got %q, exit status %d", out.String(), code)
		}
	})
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

func TestCommandModes(t *testing.T) {
	t.Setenv("GRAIL_PLAYWRIGHT", "")
	const ok = `{"Action":"pass","Package":"p"}`
	const targets = `{"Action":"output","Package":"p","Output":"FuzzA"}`
	_, closed := io.Pipe()
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	if code := Run(nil, strings.NewReader(`{"Action":"output","Package":"p","Output":"PASS output"}`+"\n"+ok), io.Discard, closed); code != 1 {
		t.Fatalf("wrote to a closed diagnostic stream, exit status %d", code)
	}
	if code := Run([]string{"-list-fuzz"}, strings.NewReader(targets), closed, io.Discard); code != 1 {
		t.Fatalf("wrote to a closed target list, exit status %d", code)
	}
	for _, tc := range []struct {
		args, input, want string
		code              int
	}{
		{"", ok, "", 0},
		{"-external", ok, "missing live comparisons", 1},
		{"-browsers", ok, "TestBrowsersStreamRevocation exercised GRAIL_RAILS_ROOT 0 times", 1},
		{"-external -browsers", ok, "Usage", 2},
		{"-repeat 0", ok, "positive", 2},
		{"-require p.TestA", ok, "p.TestA passed 0 times", 1},
		{"-standalone", ok, "tools/testlog.TestVerificationContracts passed 0 times", 1},
		{"-list-fuzz", targets, "p\tFuzzA", 0},
		{"-list-fuzz", "{", "EOF", 1},
		{"-list-fuzz -external", ok, "Usage", 2},
		{"-unknown", ok, "flag provided", 2},
	} {
		var out, log bytes.Buffer
		code := Run(strings.Fields(tc.args), strings.NewReader(tc.input), &out, &log)
		if code != tc.code || !strings.Contains(out.String()+log.String(), tc.want) {
			t.Errorf("%q: %d %s %s", tc.args, code, out.String(), log.String())
		}
	}
}

func checkBrowserReferences(t *testing.T) {
	cross := requirements{repeat: 1, required: map[testKey]bool{}}
	if err := cross.requireReferences(true, true); err != nil {
		t.Fatal(err)
	}
	names, err := Browsers()
	if err != nil {
		t.Fatal(err)
	}
	if len(cross.required) < 18 || len(cross.required) != len(names) {
		t.Fatalf("the source inventory needs at least 18 distinct tests, got %d", len(cross.required))
	}
	for _, browser := range []bool{false, true} {
		req := requirements{repeat: 1, required: make(map[testKey]bool)}
		if err := req.requireReferences(browser, false); err != nil {
			t.Fatal(err)
		}
		if browser {
			for key := range req.required {
				pkg := strings.TrimPrefix(key.Package, modulePrefix)
				if browserTest(key.Test) && (pkg == "web" || pkg == "richtext" || pkg == "actioncable") && !cross.required[key] {
					t.Errorf("missing cross-engine comparison for %s", localName(key))
				}
			}
			for use := range cross.references {
				if !browserTest(use.Test) || !req.references[use] {
					t.Errorf("cross-engine test lacks a matching live browser comparison: %v", use)
				}
			}
			for use := range req.references {
				if cross.required[use.testKey] && !cross.references[use] {
					t.Errorf("cross-engine test lacks %s: %v", use.variable, use.testKey)
				}
			}
		}
		var log bytes.Buffer
		c := checker{out: &log, req: req, comparisons: map[referenceUse]int{}}
		for use := range req.references {
			if !req.required[use.testKey] {
				t.Fatal("untracked reference test", use)
			}
			if !browser && (browserTest(use.Test) || use.variable == "GRAIL_PLAYWRIGHT") {
				t.Fatal("standalone run requires browser", use)
			}
			c.comparisons[use] = 1
		}
		if err := c.checkReferences(); err != nil {
			t.Fatal(log.String())
		}
		for _, use := range []referenceUse{
			{testKey{modulePrefix + "actioncable", "TestBrowsersStreamRevocation"}, "GRAIL_PLAYWRIGHT"},
			{testKey{modulePrefix + "actioncable", "TestBrowsersStreamRevocation"}, "GRAIL_RAILS_ROOT"},
			{testKey{modulePrefix + "cmd/grail", "TestBrowserNewApp"}, "GRAIL_PLAYWRIGHT"},
			{testKey{modulePrefix + "tools/verify", "TestBrowserTutorial"}, "GRAIL_PLAYWRIGHT"},
		} {
			if req.references[use] != browser {
				t.Fatalf("browser=%t, wrong requirement for %v", browser, use)
			}
			if browser {
				log.Reset()
				delete(c.comparisons, use)
				if err := c.checkReferences(); err == nil || !strings.Contains(log.String(), use.Test+" exercised "+use.variable) {
					t.Fatalf("lost dependency %v: %s", use, log.String())
				}
				c.comparisons[use] = 1
			}
		}
	}
}

func TestQuiet(t *testing.T) {
	const events = `{"Package":"p","Test":"TestOne","Action":"pass"}
{"Package":"p","Action":"output","Output":"ok  p 0.12s\n"}
{"Package":"p","Action":"pass"}
`
	var out bytes.Buffer
	if Run([]string{"-quiet", "-require", "p.TestOne"}, strings.NewReader(events), &out, &out) != 0 || out.String() != "1 required tests passed per run, 1 run(s)\n" {
		t.Fatal(out.String())
	}
	out.Reset()
	failed := events + `{"Action":"output","Package":"q","Output":"-test.shuffle 73\n"}
{"Package":"q","Test":"TestTwo","Action":"run"}
{"Package":"q","Action":"build-output","Output":"bad import\n"}
{"Package":"q","Test":"TestSkip","Action":"skip"}
{"Package":"q","Test":"TestTwo","Action":"fail"}
{"Package":"q","Action":"fail"}`
	if Run([]string{"-quiet"}, strings.NewReader(failed), &out, &out) == 0 {
		t.Fatal("accepted failure")
	}
	for _, want := range []string{"bad import", "UNEXPECTED SKIP", "FAIL q.TestTwo", "shuffle=73"} {
		if !strings.Contains(out.String(), want) {
			t.Error(out.String())
		}
	}
}

func TestTruncatedCrash(t *testing.T) {
	var out bytes.Buffer
	crash := "panic: broken stream\n" + strings.Repeat("trace\n", 2000) + "SIGKILL"
	input := `{"Package":"p","Test":"TestOne","Action":"run"}
{"Action":"output","Output":"` + crash
	if Run([]string{"-quiet"}, strings.NewReader(input), &out, &out) == 0 || !strings.Contains(out.String(), crash) || !strings.Contains(out.String(), "INCOMPLETE p.TestOne") {
		t.Fatalf("lost crash: %.200s", out.String())
	}
}
