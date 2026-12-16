package richtext

import (
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
)

func TestBrowserTreeRepair(t *testing.T) {
	testcases.Reference(t, "GRAIL_PLAYWRIGHT")
	shown, edit := repairedList(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "testdata/repair.mjs", string(shown.HTML), string(edit.HTML))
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
