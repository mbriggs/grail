package main

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
)

func TestGenerateJob(t *testing.T) {
	t.Parallel()
	shop := newGeneratedShop(t)
	grail := shop.generate
	mentions(t, grail("g", "job", "domain", "SendWelcome", "user_id:bigint", "name"), "domain.SendWelcomeQueue.Submit(ctx, db, args)")
	// The same job name and the same package name can both come up twice.
	grail("g", "job", "catalog/nightly", "Prune", "--every", "0 4 * * * America/Toronto")
	grail("g", "job", "billing/nightly", "prune_job", "--every", "@daily")
	registered := shop.read(workerQueues)
	mentions(t, registered, `billingnightly "example.org/shop/billing/nightly"`, "domain.SendWelcomeJob{DB: db}.Handler()", "Static, catalogNightlyPruneTask)", "Static, billingNightlyPruneTask)", "\t// grail:jobs\n")
	mentions(t, shop.read("domain/send_welcome_job.go"), "UserID int64  `json:\"user_id\"`", `= "domain-send-welcome"`)
	shop.run("go", "test", "./...")

	grail("g", "authentication")
	grail("g", "oauth")
	grail("db:prepare")
	mentions(t, shop.read(workerQueues), "runtime.Worker.Queues = append(runtime.Worker.Queues, job.MaintenancePoll(oauth.Sweep(db)))")
	// These packages share a name with an import or a variable in the worker and the tests.
	for _, pkg := range []string{"job", "runtime", "run", "err", "mcp"} {
		grail("g", "job", "tools/"+pkg, "Sync", "--every", "* * * * *")
	}
	grail("g", "job", "domain", "Greet", "loud:boolean", "volume:float", "times:integer")
	shop.run("go", "vet", "./...")
	shop.run("go", "test", "./domain", "./tools/...", "./cmd/worker")
	mentions(t, shop.run("go", "run", "./cmd/worker", "check"), "Worker configuration is valid.")

	registered = shop.read(workerQueues)
	for want, args := range map[string][]string{
		"usage:": {"domain"}, "already declares SendWelcomeQueue": {"domain", "SendWelcome"}, "--every takes a schedule": {"x", "Y", "--every", "sometimes"},
		"only you know": {"x", "Y", "id:bigint", "--every", "@daily"}, "a string, integer": {"x", "Y", "id:uuid"}, "would both be ID": {"x", "Y", "id", "i_d"},
		"the same name as its directory": {"cmd/worker", "Y"}, "such as web/reports": {"web", "Y"}, "names that work in Go code": {"my-app/nightly", "Y"},
	} {
		if _, err := shop.grail(append([]string{"g", "job"}, args...)...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v", args, err)
		}
	}
	if shop.read(workerQueues) != registered {
		t.Error("a refusal edited the worker")
	}

	// The worker's tests notice a job it doesn't know and a schedule that another replaced.
	for want, edit := range map[string][2]string{
		"the worker never ran the job": {"\truntime.Handlers = append(runtime.Handlers, domain.SendWelcomeJob{DB: db}.Handler())\n", ""},
		"the worker never schedules the job": {"\truntime.Scheduler.Static = append(runtime.Scheduler.Static, billingNightlyPruneTask)\n",
			"\truntime.Scheduler = job.Scheduler{Static: []job.Task{billingNightlyPruneTask}}\n"},
	} {
		if strings.Count(registered, edit[0]) != 1 {
			t.Fatal("missing", edit[0])
		}
		shop.write(workerQueues, strings.Replace(registered, edit[0], edit[1], 1))
		if out, err := shop.command("go", "test", "./cmd/worker"); err == nil || !strings.Contains(out, want) {
			t.Errorf("missed that %s: %s", want, out)
		}
	}
}

// A worker from before job.Runtime is updated only if nobody has edited it.
// An application can build its runtime in main.go, without the generated queues.go.
func TestGenerateJobWithOwnWorker(t *testing.T) {
	t.Parallel()
	shop := newGeneratedShop(t)
	const worker = "package main\n\nfunc main() {}\n"
	shop.write(workerMain, worker)
	out := shop.generate("g", "job", "catalog/device", "CheckFiles", "--every", "*/10 * * * *")
	mentions(t, out, "This application has a worker of its own", "CheckFilesJob{DB: db}.Handler()", "Keep every recurring task in one Scheduler")
	mentions(t, shop.read("catalog/device/check_files_job.go"), "type CheckFilesJob struct")
	if shop.read(workerMain) != worker {
		t.Error("edited the application's worker")
	}
	if _, err := os.Stat(shop.app.path(workerQueues)); !errors.Is(err, fs.ErrNotExist) {
		t.Error("wrote a queues.go that nothing calls", err)
	}
}

func TestGenerateJobForEarlierWorker(t *testing.T) {
	t.Parallel()
	shop := newGeneratedShop(t)
	earlier := resource{Module: "example.org/shop", SQLite: true}
	render := func(name string) string {
		t.Helper()
		src, err := earlier.render(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(src)
	}
	grail := shop.generate
	grail("g", "worker")
	entry, queues := render("worker_before_runtime"), render("queues_before_runtime")
	edited := strings.Replace(queues, "return job.Worker{}, nil", "return job.Worker{Concurrency: 2}, nil", 1)
	shop.write(workerMain, entry)
	shop.write(workerQueues, edited)
	out := grail("g", "job", "reports", "Send", "--every", "@daily")
	mentions(t, out, "runtime.Handlers = append(runtime.Handlers, reports.SendJob{DB: db}.Handler())", "one Scheduler", "return job.Runtime{Worker: worker} from queues", "runtime.Run(ctx, db)")
	if shop.read(workerMain) != entry || shop.read(workerQueues) != edited {
		t.Error("changed an edited worker")
	}
	// Authentication keeps an earlier worker as it is, and adds its mail.
	grail("g", "authentication")
	grail("db:prepare")
	mentions(t, shop.read(workerMain), "worker, err = withPasswordMail(worker, db, delivery)")
	if shop.read(workerQueues) != edited {
		t.Error("authentication changed the queues")
	}
	shop.run("go", "vet", "./...")

	shop.write(workerQueues, queues)
	const helper = "cmd/worker/helper.go"
	shop.write(helper, "package main\n")
	mentions(t, grail("g", "job", "reports", "Digest"), "return job.Runtime{Worker: worker} from queues")
	if err := sourceRoot(t, shop.app.dir).Remove(helper); err != nil {
		t.Fatal(err)
	}
	grail("g", "job", "reports", "Archive")
	mentions(t, shop.read(workerMain), "runtime.Run(", "runtime, err = withPasswordMail(runtime, db, delivery)")
	mentions(t, shop.read(workerQueues), "reports.ArchiveJob{DB: db}.Handler()")
	shop.run("go", "vet", "./...")
	shop.run("go", "test", "./reports", "./cmd/worker")

	// An entry point of the application's own may run only part of what queues returns.
	shop.write(workerMain, strings.Replace(shop.read(workerMain), "return runtime.Run(job.WithLogging(ctx, nil), db)", "_ = runtime.Run\n\treturn runtime.Worker.Run(job.WithLogging(ctx, nil))", 1))
	before := shop.read(workerQueues)
	mentions(t, grail("g", "job", "reports", "Purge"), "has to call Run on that job.Runtime")
	// The marker has to come after the runtime, at the function's own level.
	shop.write(workerMain, strings.Replace(shop.read(workerMain), "runtime.Worker.Run(job.WithLogging(ctx, nil))", "runtime.Run(job.WithLogging(ctx, nil), db)", 1))
	// A test can't call queues once it takes something of the application's own.
	shop.write(workerQueues, strings.Replace(before, "mail *mailer.Delivery)", "mail *mailer.Delivery, shop string)", 1))
	mentions(t, grail("g", "job", "reports", "Print"), "queues takes other arguments there")
	mentions(t, shop.read(workerQueues), "reports.PrintJob{DB: db}.Handler()")
	if out, err := shop.command("ls", "cmd/worker"); err != nil || strings.Contains(out, "print") {
		t.Error("wrote a test that can't compile", err, out)
	}
	shop.write(workerQueues, strings.Replace(before, "mail *mailer.Delivery)", "mail mailer.Delivery)", 1))
	mentions(t, grail("g", "job", "reports", "Copy"), "queues takes other arguments there")
	for name, body := range map[string][2]string{
		"Early":  {"\tvar runtime job.Runtime\n", "\t// grail:jobs\n\tvar runtime job.Runtime\n"},
		"Late":   {"\treturn runtime, nil\n", "\treturn runtime, nil\n\t// grail:jobs\n"},
		"Inline": {"\tvar runtime job.Runtime\n", "\tvar runtime job.Runtime // grail:jobs\n"},
		"Nested": {"\tvar runtime job.Runtime\n", "\tvar runtime job.Runtime\n\tif db != nil {\n\t\t// grail:jobs\n\t}\n"},
	} {
		moved := strings.Replace(strings.Replace(before, "\t// grail:jobs\n", "", 1), body[0], body[1], 1)
		shop.write(workerQueues, moved)
		mentions(t, grail("g", "job", "reports", name), "Add this where it builds its job.Runtime")
		if shop.read(workerQueues) != moved {
			t.Errorf("%s: added a job at a marker out of place", name)
		}
	}
}
