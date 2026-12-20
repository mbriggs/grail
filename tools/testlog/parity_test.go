package testlog

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestParityProof(t *testing.T) {
	const pkg = modulePrefix + "mailer"
	const name = "TestCaptureParity"
	const key = pkg + "." + name
	event := func(suffix string) string {
		return fmt.Sprintf(`{"Action":"pass","Package":%q,"Test":%q}`+"\n", pkg, name+suffix)
	}
	pg, lite, parent := event("/Postgres"), event("/SQLite"), event("")
	enginePair := pg + lite + parent
	for _, tc := range []struct {
		name, passes string
		repeat       int
		valid        bool
	}{
		{"both", enginePair, 1, true},
		{"repeated", enginePair + enginePair, 2, true},
		{"case", event("/sqlite") + event("/postgres") + parent, 1, true},
		{"no engines", parent, 1, false},
		{"postgres only", pg + parent, 1, false},
		{"sqlite only", lite + parent, 1, false},
		{"nested label", pg + event("/SQLite/inner") + parent, 1, false},
		{"duplicate", pg + pg + lite + parent, 1, false},
		{"wrong run", pg + pg + parent + lite + lite + parent, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := parseRequirements(key, tc.repeat)
			if err != nil {
				t.Fatal(err)
			}
			log := new(bytes.Buffer)
			stream := tc.passes + fmt.Sprintf(`{"Action":"pass","Package":%q}`, pkg)
			err = checkWith(strings.NewReader(stream), log, func(string) string { return "" }, req)
			if (err == nil) != tc.valid || !tc.valid && !strings.Contains(log.String(), "matching engine pair") {
				t.Fatalf("accepted=%t want %t: %v\n%s", err == nil, tc.valid, err, log)
			}
		})
	}
}
