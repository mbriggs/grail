package main

import (
	"strings"
	"testing"
)

// The cleanup uses the names that the application gave to the job package, the
// runtime and the database.
func TestAddMaintenance(t *testing.T) {
	t.Parallel()
	src, err := resource{Module: "example.org/shop"}.render("queues")
	if err != nil {
		t.Fatal(err)
	}
	renamed := strings.NewReplacer(`"github.com/mbriggs/grail/job"`, `jobs "github.com/mbriggs/grail/job"`, "job.Runtime", "jobs.Runtime",
		"db record.DB", "store record.DB", "var runtime", "var all", "return runtime", "return all").Replace(string(src))
	for want, src := range map[string]string{
		"runtime.Worker.Queues = append(runtime.Worker.Queues, job.MaintenancePoll(oauth.Sweep(db)))": string(src),
		"all.Worker.Queues = append(all.Worker.Queues, jobs.MaintenancePoll(oauth.Sweep(store)))":     renamed,
	} {
		out, err := addSweep([]byte(src))
		if err != nil || !strings.Contains(string(out), want) {
			t.Errorf("%v %s", err, out)
		}
		if again, err := addSweep(out); err != nil || string(again) != string(out) {
			t.Error("added it twice", err)
		}
	}
	// Another package has the name, so the application adds the cleanup itself.
	taken := strings.Replace(string(src), "import (", "import (\n\t\"example.org/shop/billing/oauth\"", 1)
	if out, err := addSweep([]byte(taken)); out != nil || err != nil {
		t.Errorf("%v %s", err, out)
	}
	aliased := strings.Replace(string(src), "import (", "import (\n\tgrailoauth \"github.com/mbriggs/grail/oauth\"", 1)
	if out, err := addSweep([]byte(aliased)); err != nil || !strings.Contains(string(out), "job.MaintenancePoll(grailoauth.Sweep(db))") {
		t.Errorf("%v %s", err, out)
	}
}
