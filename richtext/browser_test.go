package richtext

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

// grail:cross runs this comparison in all three browser engines.
func TestBrowserTreeRepair(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	shown, edit := repairedList(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := testcases.Node(ctx, "testdata/repair.mjs", string(shown.HTML), string(edit.HTML))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	d, err := Scan(string(out), func(token string) (string, error) {
		if token != "allowed" {
			t.Fatalf("unexpected token %q", token)
		}
		return "id-" + token, nil
	})
	if err != nil || len(d.References()) != 1 {
		t.Fatal(d.References(), err)
	}
	revoked, err := d.Editor(nil, "?")
	if err != nil || revoked.HTML != "<li></li><li>x</li>y??" {
		t.Fatal(revoked, err)
	}
}

// grail:cross runs this comparison in all three browser engines.
func TestBrowserMXSSCorpus(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	paths, err := filepath.Glob("testdata/mxss/*.html")
	if err != nil || len(paths) == 0 {
		t.Fatal(paths, err)
	}
	type payload struct {
		Name string `json:"name"`
		HTML string `json:"html"`
	}
	cases := make([]payload, 0, len(paths))
	for _, path := range paths {
		raw, readErr := os.ReadFile(path) //nolint:gosec // Checked-in testdata glob.
		if readErr != nil {
			t.Fatal(readErr)
		}
		parsed, parseErr := Parse(string(raw))
		if parseErr != nil {
			t.Fatalf("%s: %v", path, parseErr)
		}
		cases = append(cases, payload{Name: filepath.Base(path), HTML: string(parsed.HTML)})
	}
	encoded, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := testcases.Node(ctx, "testdata/mxss.mjs")
	cmd.Stdin = bytes.NewReader(encoded)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
