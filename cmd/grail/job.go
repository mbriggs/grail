package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/internal/naming"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/recordgen"
)

const jobUsage = `usage: grail generate job PACKAGE NAME [ARGUMENT:TYPE ...] [--every SCHEDULE]`

// jobArgument is a field of the arguments that a job keeps in the database.
type jobArgument struct{ Column, Name, Type, Example string }

var jobTypes = map[string][2]string{
	"string": {"string", `"example"`}, "text": {"string", `"example"`}, "integer": {"int32", "7"}, "bigint": {"int64", "7"},
	"boolean": {"bool", "true"}, "float": {"float64", "1.5"},
}

type generatedJob struct {
	Module, Dir, Package string
	Name                 string // Such as Prune.
	Queue, Every         string
	Arguments            []jobArgument
	SQLite               bool
}

func (g generatedJob) Import() string { return g.Module + "/" + g.Dir }

// TestName is unique in cmd/worker, where the jobs of every package have a test.
func (g generatedJob) TestName() string {
	return recordgen.GoName(strings.ReplaceAll(g.Dir, "/", "_")) + g.Name + "Job"
}

// Alias is how other packages import the job's, clear of the names in the worker
// and in the generated tests.
func (g generatedJob) Alias() string {
	switch g.Package {
	case "admin", "args", "boot", "check", "ctx", "db", "done", "e", "err", "errors", "fmt", "job", "jobtest", "mail", "mailer",
		"mcp", "oauth", "os", "poll", "queues", "report", "run", "runtime", "signal", "slices", "slog", "syscall", "t", "task", "tasks", "testapp", "testing":
		return g.Package + "jobs"
	}
	return g.Package
}

// Imported is the job's package in an import list.
func (g generatedJob) Imported() string { return importAs(g.Alias(), g.Import()) }

func importAs(name, from string) string {
	if name == path.Base(from) {
		return strconv.Quote(from)
	}
	return name + " " + strconv.Quote(from)
}

func (g generatedJob) file() string { return naming.Snake(g.Name) + "_job" }

func (g generatedJob) render(name string) ([]byte, error) {
	var b bytes.Buffer
	if err := templates.ExecuteTemplate(&b, name+".tmpl", g); err != nil {
		return nil, err
	}
	return format.Source(b.Bytes())
}

// registration adds the job to the worker's runtime. The variable is named for the
// package too, because two packages can have a job of the same name.
func (g generatedJob) registration(pkg, runtime, db string) string {
	text := fmt.Sprintf("%[1]s.Handlers = append(%[1]s.Handlers, %[2]s.%[3]sJob{DB: %[4]s}.Handler())\n", runtime, pkg, g.Name, db)
	if g.Every == "" {
		return text
	}
	return text + fmt.Sprintf("%[1]s, err := %[2]s.%[3]sSchedule()\nif err != nil {\n\treturn %[4]s, err\n}\n%[4]s.Scheduler.Static = append(%[4]s.Scheduler.Static, %[1]s)\n", g.task(), pkg, g.Name, runtime)
}

// task is the variable that holds the schedule.
func (g generatedJob) task() string {
	task := recordgen.GoName(strings.ReplaceAll(g.Dir, "/", "_") + "_" + naming.Snake(g.Name) + "_task")
	return strings.ToLower(task[:1]) + task[1:]
}

// job writes a queue, its handler and its schedule, and registers them in the worker.
func (c cli) job(ctx context.Context, migrations string, args []string) (result error) {
	g, err := c.parseJob(args)
	if err != nil {
		return err
	}
	if err = c.checkBootDatabase(g.SQLite); err != nil {
		return err
	}
	root, err := os.OpenRoot(c.path("."))
	if err != nil {
		return err
	}
	defer closeResource(root, &result)
	if err = c.checkJobPackage(&g); err != nil {
		return err
	}
	files, update, note, err := c.jobFiles(g)
	if err != nil {
		return err
	}
	if err = refuseExisting(root, slices.Collect(maps.Keys(files))); err != nil {
		return err
	}
	update.tidy = func() error { return c.tidyModule(ctx, c.path(".")) }
	if err = withJobMigrations(migrations, g.SQLite, func() error { return writeScaffold(root, "", files, update) }); err != nil {
		return err
	}
	c.say(fmt.Sprintf("Run bin/grail db:prepare if the worker is new. To add a job, call %s.%sQueue.Submit(ctx, db, args), or Enqueue(ctx, tx, args) inside a transaction.", g.Package, g.Name))
	if note != "" {
		c.say(note)
	}
	return nil
}

// jobFiles renders the job and its tests, and adds it to the worker or says how to.
func (c cli) jobFiles(g generatedJob) (files map[string][]byte, update scaffoldUpdate, note string, err error) {
	files = map[string][]byte{}
	for file, name := range map[string]string{g.file() + ".go": "job", g.file() + "_test.go": "job_test"} {
		if files[g.Dir+"/"+file], err = g.render(name); err != nil {
			return nil, update, "", err
		}
	}
	update, note, err = c.registerJob(g, files)
	if err != nil || note != "" {
		return files, update, note, err
	}
	if !standardQueues(update, files) {
		return files, update, "cmd/worker has no test for this job, because queues takes other arguments there.", nil
	}
	files["cmd/worker/"+naming.Snake(g.TestName())+"_test.go"], err = g.render("job_worker_test")
	return files, update, "", err
}

func (c cli) parseJob(args []string) (g generatedJob, err error) {
	if g.SQLite = len(args) > 0 && args[0] == "--sqlite"; g.SQLite {
		args = args[1:]
	}
	if g.Every, args, err = cutFlag(args, "--every"); err != nil {
		return g, err
	}
	if i := slices.IndexFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "-") }); i >= 0 {
		return g, fmt.Errorf("job has no flag %s\n\n%s", args[i], jobUsage)
	}
	if len(args) < 2 {
		return g, fmt.Errorf("a job needs a package and a name\n\n%s", jobUsage)
	}
	g.Dir = strings.Trim(args[0], "/")
	name := naming.Snake(args[1])
	if slices.ContainsFunc(strings.Split(g.Dir, "/"), func(dir string) bool { return !token.IsIdentifier(dir) || dir[0] == '_' }) {
		return g, fmt.Errorf("%s can't hold a job. Use directories with names that work in Go code, such as catalog/nightly", args[0])
	}
	if !identifier.MatchString(name) || name[0] == '_' {
		return g, fmt.Errorf("%q can't be a job's name. Use letters and digits, such as SendDigest", args[1])
	}
	name = strings.TrimSuffix(name, "_job")
	g.Name = recordgen.GoName(name)
	g.Queue = strings.ReplaceAll(strings.ReplaceAll(g.Dir, "/", "-")+"-"+name, "_", "-")
	if g.Module, err = c.applicationModule(); err != nil {
		return g, err
	}
	if g.Arguments, err = jobArguments(args[2:]); err != nil {
		return g, err
	}
	if g.Every == "" {
		return g, nil
	}
	if len(g.Arguments) > 0 {
		return g, errors.New("a schedule needs a value for each argument, which only you know. Leave out --every, then add the schedule with job.Recurring and your values")
	}
	if _, err = job.Recurring(g.Queue, g.Every, job.Queue[struct{}](g.Queue), struct{}{}, job.Options{}); err != nil {
		return g, fmt.Errorf("--every takes a schedule, such as \"0 4 * * * America/Toronto\": %w", err)
	}
	return g, nil
}

func jobArguments(args []string) (all []jobArgument, err error) {
	for _, arg := range args {
		column, kind, typed := strings.Cut(arg, ":")
		if !typed {
			kind = "string"
		}
		goType, ok := jobTypes[kind]
		if !ok {
			return nil, fmt.Errorf("%s: a job's argument is a string, integer, bigint, boolean or float. Add others to the struct yourself", arg)
		}
		if column = naming.Snake(column); !identifier.MatchString(column) || column[0] == '_' {
			return nil, fmt.Errorf("%s: %q can't be an argument's name. Use lowercase letters, digits and underscores", arg, column)
		}
		if slices.ContainsFunc(all, func(a jobArgument) bool { return a.Name == recordgen.GoName(column) }) {
			return nil, fmt.Errorf("two arguments would both be %s", recordgen.GoName(column))
		}
		all = append(all, jobArgument{Column: column, Name: recordgen.GoName(column), Type: goType[0], Example: goType[1]})
	}
	return all, nil
}

// checkJobPackage takes the package's name from its files, or from its directory, and
// refuses names that it already declares.
func (c cli) checkJobPackage(g *generatedJob) error {
	name, declared, err := c.declaredNames(g.Dir)
	if err != nil {
		return err
	}
	for _, suffix := range []string{"Queue", "Args", "Job", "Schedule"} {
		if declared[g.Name+suffix] {
			return fmt.Errorf("%s already declares %s", g.Dir, g.Name+suffix)
		}
	}
	g.Package = path.Base(g.Dir)
	unusable := g.Package == "main" || resourcePackage(g.Package, "_") != g.Package && g.Package != "domain"
	if unusable || name != "" && name != g.Package {
		return fmt.Errorf("a job's package needs the same name as its directory, and one that Go code here doesn't use yet. Put this in a package such as %s/reports", g.Dir)
	}
	return nil
}

// declaredNames reads a package that may not exist yet.
func (c cli) declaredNames(dir string) (pkg string, declared map[string]bool, err error) {
	declared = map[string]bool{}
	entries, err := os.ReadDir(c.path(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return "", declared, nil
	}
	if err != nil {
		return "", nil, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := readSource(c.path(dir), name)
		if err != nil {
			return "", nil, err
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
		if err != nil {
			return "", nil, err
		}
		pkg = file.Name.Name
		for _, id := range packageNames(file) {
			declared[id.Name] = true
		}
	}
	return pkg, declared, nil
}

// registerJob adds the job to the generated worker, making or updating the worker if no
// one has edited it. Otherwise it says what to add.
func (c cli) registerJob(g generatedJob, files map[string][]byte) (update scaffoldUpdate, note string, err error) {
	bare := resource{Module: g.Module, SQLite: g.SQLite}
	queues, err := bare.render("queues")
	if err != nil {
		return update, "", err
	}
	entry, err := readSource(c.path("."), workerMain)
	if errors.Is(err, fs.ErrNotExist) {
		if files[workerMain], err = bare.render("worker"); err != nil {
			return update, "", err
		}
		files[workerQueues], err = g.addTo(queues)
		return update, "", err
	}
	if err != nil {
		return update, "", err
	}
	src, err := readSource(c.path("."), workerQueues)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return update, "", err
	}
	next, err := c.currentWorker(bare, entry, src)
	if err != nil {
		return update, "", err
	}
	if next != nil {
		update.edits = append(update.edits, sourceEdit{path: workerMain, before: entry, after: next})
		queues, err = g.addTo(queues)
	} else {
		queues, err = g.addTo(src)
	}
	if err != nil {
		return update, "", err
	}
	if queues == nil {
		return scaffoldUpdate{}, g.manual(src), nil
	}
	if next == nil && !c.runsRuntime(entry) {
		return scaffoldUpdate{}, g.manual(src) + "\n\ncmd/worker/main.go has to call Run on that job.Runtime. Its Worker alone runs no handlers or schedules.", nil
	}
	update.edits = append(update.edits, sourceEdit{path: workerQueues, before: src, after: queues})
	return update, "", nil
}

// currentWorker renders the entry point that replaces an earlier one, if nobody has
// edited that one or its queues. It returns nil for any other.
func (c cli) currentWorker(bare resource, entry, queues []byte) ([]byte, error) {
	untouched, err := bare.render("queues_before_runtime")
	if err != nil || !bytes.Equal(queues, untouched) {
		return nil, err
	}
	// Other files there, such as tests, may use what queues returns.
	others, err := os.ReadDir(c.path("cmd/worker"))
	if err != nil || len(others) != 2 {
		return nil, err
	}
	file, err := parser.ParseFile(token.NewFileSet(), workerMain, entry, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	withMail := bare
	for _, imp := range file.Imports {
		if imp.Name != nil && imp.Name.Name == "domain" {
			withMail.Domain = strings.TrimPrefix(strings.Trim(imp.Path.Value, `"`), bare.Module+"/")
		}
	}
	for _, r := range []resource{bare, withMail} {
		earlier, err := r.render("worker_before_runtime")
		if err != nil {
			return nil, err
		}
		if bytes.Equal(entry, earlier) {
			return r.render("worker")
		}
	}
	return nil, nil
}

// runsRuntime reports an entry point that runs all that queues returns.
func (c cli) runsRuntime(entry []byte) bool {
	file, err := parser.ParseFile(token.NewFileSet(), workerMain, entry, parser.SkipObjectResolution)
	if err != nil {
		return false
	}
	var runtime string
	for node := range ast.Preorder(file) {
		switch n := node.(type) {
		case *ast.AssignStmt:
			if name, ok := n.Lhs[0].(*ast.Ident); ok && callsQueues(n.Rhs[0]) {
				runtime = name.Name
			}
		case *ast.CallExpr:
			method, ok := n.Fun.(*ast.SelectorExpr)
			if ok && runtime != "" && typeName(method.X) == runtime && (method.Sel.Name == "Run" || method.Sel.Name == "RunProcesses") {
				return true
			}
		}
	}
	return false
}

func callsQueues(expr ast.Expr) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}
	name, ok := call.Fun.(*ast.Ident)
	return ok && name.Name == "queues"
}

// manual says what to add to a worker that the application has changed.
func (g generatedJob) manual(queues []byte) string {
	text := "This application has a worker of its own, so nothing there changed and it has no test for this job. Add this where it builds its job.Runtime:\n\n\t" +
		strings.ReplaceAll(strings.TrimSpace(g.registration(g.Alias(), "runtime", "db")), "\n", "\n\t")
	if g.Every != "" {
		text += "\n\nKeep every recurring task in one Scheduler. A second one would replace the first one's tasks."
	}
	if bytes.Contains(queues, []byte("job.Worker")) {
		text += "\n\nYour queues function returns a job.Worker, which runs no schedules. To change it:\n" +
			"  - return job.Runtime{Worker: worker} from queues, with the worker that it returns now\n" +
			"  - in cmd/worker/main.go, call runtime.Check(db) and runtime.Run(ctx, db)\n" +
			"  - there, look for work in runtime.Handlers as well as in runtime.Worker.Queues\n" +
			"  - let withPasswordMail, if you have it, add its poll to runtime.Worker.Queues"
	}
	return text
}

// addTo registers the job at the marker in queues. It returns nil without one, or if
// the function there builds no job.Runtime.
func (g generatedJob) addTo(src []byte) ([]byte, error) {
	if len(src) == 0 { // The worker builds its runtime in another file.
		return nil, nil
	}
	jobs, err := readJobs(src)
	if err != nil {
		return nil, err
	}
	file, files := jobs.file, jobs.set
	if jobs.fn == nil || g.Every != "" && availableName(file, g.task()) != g.task() {
		return nil, nil
	}
	name, err := namedImport(file, g.Import())
	if err != nil {
		return nil, err
	}
	var imports string
	if name == "" {
		if name = availableName(file, g.Alias()); name != g.Alias() {
			name = availableName(file, strings.NewReplacer("/", "", "_", "").Replace(g.Dir))
		}
		imports = importAs(name, g.Import())
	}
	src = slices.Insert(bytes.Clone(src), files.PositionFor(jobs.marker, false).Offset, []byte(g.registration(name, jobs.runtime, jobs.db)+"\n")...)
	if imports != "" {
		src = insertRouteImports(files, file, src, imports)
	}
	return format.Source(src)
}

// workerJobs is where the application adds its jobs. Its fn is nil if the marker isn't
// in a function that builds a job.Runtime.
type workerJobs struct {
	set         *token.FileSet
	file        *ast.File
	fn          *ast.FuncDecl
	marker      token.Pos
	runtime, db string
}

func readJobs(src []byte) (jobs workerJobs, err error) {
	jobs.set = token.NewFileSet()
	if jobs.file, err = parser.ParseFile(jobs.set, workerQueues, src, parser.ParseComments|parser.SkipObjectResolution); err != nil {
		return jobs, err
	}
	fn, marker := jobMarker(jobs.set, jobs.file)
	if fn == nil || !returnsRuntime(fn) {
		return jobs, nil
	}
	jobs.marker, jobs.runtime, jobs.db = marker, declared(fn, "Runtime", marker), parameter(fn, "DB")
	if jobs.runtime != "" && jobs.db != "" {
		jobs.fn = fn
	}
	return jobs, nil
}

// standardQueues reports whether a test can call queues the way a new worker has it.
func standardQueues(update scaffoldUpdate, files map[string][]byte) bool {
	src := files[workerQueues]
	for _, edit := range update.edits {
		if edit.path == workerQueues {
			src = edit.after
		}
	}
	jobs, err := readJobs(src)
	if err != nil || jobs.fn == nil || jobs.fn.Name.Name != "queues" {
		return false
	}
	params := jobs.fn.Type.Params.List
	if len(params) != 2 {
		return false
	}
	_, pointer := params[1].Type.(*ast.StarExpr)
	return len(params[0].Names) == 1 && len(params[1].Names) == 1 &&
		typeName(params[0].Type) == "DB" && pointer && typeName(starless(params[1].Type)) == "Delivery"
}

func jobMarker(files *token.FileSet, file *ast.File) (*ast.FuncDecl, token.Pos) {
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
			if at := markerIn(files, file, fn, "// grail:jobs"); at.IsValid() {
				return fn, at
			}
		}
	}
	return nil, token.NoPos
}

// markerIn finds the function's only marker, on a line of its own, outside of any other
// statement and before the function returns.
func markerIn(files *token.FileSet, file *ast.File, fn *ast.FuncDecl, marker string) (at token.Pos) {
	for _, group := range file.Comments {
		for _, c := range group.List {
			if strings.TrimSpace(c.Text) != marker || c.Pos() < fn.Body.Pos() || c.Pos() > fn.Body.End() {
				continue
			}
			line := files.PositionFor(c.Pos(), false).Line
			inside := slices.ContainsFunc(fn.Body.List, func(s ast.Stmt) bool {
				_, returns := s.(*ast.ReturnStmt)
				return s.Pos() < c.Pos() && (returns || line <= files.PositionFor(s.End(), false).Line)
			})
			if at.IsValid() || inside {
				return token.NoPos
			}
			at = c.Pos()
		}
	}
	return at
}

func returnsRuntime(fn *ast.FuncDecl) bool {
	results := fn.Type.Results
	return results != nil && len(results.List) == 2 && typeName(results.List[0].Type) == "Runtime" && typeName(results.List[1].Type) == "error"
}

// declared finds a variable of the type that the function makes before a position.
func declared(fn *ast.FuncDecl, typ string, before token.Pos) string {
	for _, stmt := range fn.Body.List {
		decl, ok := stmt.(*ast.DeclStmt)
		if !ok || stmt.End() > before {
			continue
		}
		gen, ok := decl.Decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gen.Specs {
			if value, ok := spec.(*ast.ValueSpec); ok && len(value.Names) == 1 && typeName(value.Type) == typ {
				return value.Names[0].Name
			}
		}
	}
	return localOf(fn, typ, before)
}
