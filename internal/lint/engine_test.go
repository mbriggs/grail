package lint

import (
	"os"
	"slices"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestEngineFence(t *testing.T) {
	data, err := os.ReadFile("../../.golangci.yml")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Linters struct {
			Settings struct {
				Depguard struct {
					Rules map[string]struct {
						Files []string
						Deny  []struct{ Pkg string }
					}
				}
			}
		}
	}
	if err = yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	rule := cfg.Linters.Settings.Depguard.Rules["engine-assertions"]
	if len(rule.Deny) != 1 || rule.Deny[0].Pkg != assertionPath+"$" {
		t.Fatal(rule.Deny)
	}
	want := []string{"$all", "!${base-path}/" + nestedEngine + "**/*.go"}
	for _, name := range engineNames {
		want = append(want, "!${base-path}/"+name+"/*.go")
	}
	slices.Sort(want)
	slices.Sort(rule.Files)
	if !slices.Equal(want, rule.Files) {
		t.Fatalf("depguard %v, engine packages %v", rule.Files, want)
	}
	if !enginePackage(recordPath+"/internal/batch") || enginePackage(recordPath+"/internalized") || enginePackage("example.org/record") {
		t.Fatal("engine scope")
	}
}
