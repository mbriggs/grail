package locale_test

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/store/locale"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/model"
)

const name = "Tea %{count} %s & <Thé>"

func trace(code string, failures int64) [6]string {
	m := locale.For(code)
	issue := func(kind, fallback string) string {
		text := m.ProductError(model.Issue{Field: "inventory_count", Code: kind})
		if text == "" {
			return fallback
		}
		return text
	}
	return [6]string{
		m.Text("Edit product"), m.Text("100% ready"),
		issue("invalid", "Stock cannot be negative."), issue("multiple", "Use one value."),
		m.Subject(name), m.Delivery(failures, 3, 1234, 5678, time.Date(2025, 1, 1, 12, 30, 0, 0, time.UTC)),
	}
}

func TestRailsStaffMessages(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	cmd := exec.CommandContext(t.Context(), "ruby", "-I"+root+"/activesupport/lib", "-I"+root+"/activemodel/lib", "-I"+root+"/activejob/lib", "testdata/messages.rb")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	lines := bytes.Split(bytes.TrimSpace(out), []byte("\n"))
	if len(lines) != 6 {
		t.Fatalf("unexpected job count: %s", out)
	}
	for i, line := range lines {
		var want [6]string
		if err := json.Unmarshal(line, &want); err != nil {
			t.Fatal(err)
		}
		code := []string{"en", "fr-CA", "en"}[i/2]
		if got := trace(code, int64(i%2+1)); got != want {
			t.Errorf("%s: %q, want %q", code, got, want)
		}
	}
}

func TestStaffMessages(t *testing.T) {
	en := [6]string{"Edit product", "100% ready", "Stock cannot be negative.", "Use one value.",
		"Restock delivery failures for " + name, "Batch 1234 failed to deliver 1 notification out of 3 for /products/5678"}
	fr := [6]string{"Modifier le produit", "100% ready", "La quantité en stock ne peut pas être négative.", "Soumettez une seule valeur.",
		"Échec des avis de retour en stock pour " + name, "Lot 1234 terminé le 2025-01-01 à 12 h 30 UTC. 2 avis non livrés sur 3. /products/5678"}
	var group sync.WaitGroup
	start := make(chan struct{})
	for i := range 32 {
		group.Go(func() {
			<-start
			code := []string{"", "fr-CA", "en", "ja"}[i%4]
			if got := locale.For(code).ProductError(model.Issue{Field: "name", Code: "unknown"}); got != "" {
				t.Error(got)
			}
			count, want := int64(1), en
			if code == "fr-CA" {
				count, want = 2, fr
			}
			if got := trace(code, count); got != want {
				t.Errorf("%s: %q, want %q", code, got, want)
			}
		})
	}
	close(start)
	group.Wait()
}
