package main

import (
	"strings"
	"testing"
)

func TestEvents(t *testing.T) {
	for name, tc := range map[string]struct {
		events, log, err string
	}{
		"passes":      {`{"Action":"run","Package":"p","Test":"TestA"}{"Action":"pass","Package":"p","Test":"TestA"}{"Action":"pass","Package":"p","Elapsed":1.5}`, "", ""},
		"may skip":    {`{"Action":"pass","Package":"p","Test":"TestA"}{"Action":"attr","Package":"p","Test":"TestRailsA/sub","Key":"grail.missing","Value":"GRAIL_RAILS_ROOT"}{"Action":"skip","Package":"p","Test":"TestRailsA/sub"}{"Action":"skip","Package":"q"}`, "", ""},
		"no reason":   {`{"Action":"pass","Package":"p","Test":"TestA"}{"Action":"skip","Package":"p","Test":"TestRailsA"}`, "SKIPPED p.TestRailsA\n", "1 tests"},
		"skips":       {`{"Action":"pass","Package":"p","Test":"TestB"}{"Action":"output","Package":"p","Test":"TestA","Output":"no tool\n"}{"Action":"skip","Package":"p","Test":"TestA"}`, "SKIPPED p.TestA\nno tool\n", "1 tests"},
		"only skips":  {`{"Action":"attr","Package":"p","Test":"TestBrowserA","Key":"grail.missing"}{"Action":"skip","Package":"p","Test":"TestBrowserA"}{"Action":"pass","Package":"p"}`, "", "no tests ran"},
		"nothing":     {`{"Action":"pass","Package":"p"}`, "", "no tests ran"},
		"fails":       {`{"Action":"output","Package":"p","Output":"-test.shuffle 7\n"}{"Action":"output","Package":"p","Test":"TestA","Output":"wrong\n"}{"Action":"fail","Package":"p","Test":"TestA"}`, "FAIL p.TestA -shuffle=7\nwrong\n", "2 tests"},
		"build":       {`{"Action":"build-output","ImportPath":"p","Output":"undefined: x\n"}{"Action":"build-fail","ImportPath":"p"}`, "undefined: x\n", "1 tests"},
		"dies":        {`{"Action":"run","Package":"p","Test":"TestA"}{"Action":"output","Package":"p","Test":"TestA","Output":"half\n"}{"Action":"fail","Package":"p"}`, "FAIL p\nNEVER ENDED p.TestA\nhalf\n", "2 tests"},
		"is cut off":  {`{"Action":"pass","Package":"p","Test":"TestB"}{"Action":"start","Package":"p"}`, "NEVER ENDED p\n", "1 tests"},
		"isn't JSON":  {`{"Action":"start","Package":"p"}` + "\npanic: oh no\n", "NEVER ENDED p\n", "invalid"},
		"passes half": {`{"Action":"run","Package":"p","Test":"TestB"}{"Action":"pass","Package":"p","Test":"TestA"}{"Action":"pass","Package":"p"}`, "NEVER ENDED p.TestB\n", "1 tests"},
	} {
		t.Run(name, func(t *testing.T) {
			var log strings.Builder
			times := map[string]int64{}
			err := checkEvents(strings.NewReader(tc.events), &log, live, times)
			if (err == nil) != (tc.err == "") || err != nil && !strings.Contains(err.Error(), tc.err) {
				t.Fatal(err)
			}
			if !strings.HasPrefix(log.String(), tc.log) || tc.log == "" && log.Len() > 0 {
				t.Fatalf("logged %q", log.String())
			}
			if name == "isn't JSON" && !strings.Contains(log.String(), "oh no") {
				t.Fatalf("lost the panic: %q", log.String())
			}
			if name == "passes" && times["p"] != 1500 {
				t.Fatal(times)
			}
		})
	}
}

func TestEmptyPackage(t *testing.T) {
	var log strings.Builder
	events := `{"Action":"pass","Package":"p","Test":"TestA"}{"Action":"pass","Package":"p"}{"Action":"pass","Package":"q"}`
	if err := checkEvents(strings.NewReader(events), &log, nil, map[string]int64{}); err == nil || log.String() != "NO TESTS IN q\n" {
		t.Fatal(err, log.String())
	}
}
