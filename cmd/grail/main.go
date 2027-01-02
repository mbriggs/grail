package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mbriggs/grail/internal/sqlitefile"
	"github.com/mbriggs/grail/migrate"
	migratepg "github.com/mbriggs/grail/migrate/pg"
	_ "modernc.org/sqlite"
)

const usage = `grail new [--sqlite] [--module PATH] [--source CHECKOUT] DIRECTORY
grail check --deploy [--json]
grail lint [FILE|DIRECTORY ... | -]
grail fmt [-w | --check] [FILE|DIRECTORY ... | -]
grail server [-b HOST] [-p PORT] [--no-reload] [--debug-errors] [--worker ./cmd/worker]
grail routes [--json] [FILTER ...]
grail generate migration [--sqlite] NAME [field:type[:index|uniq] ...]
grail generate authentication [--sqlite]
grail generate accounts [--sqlite]
grail generate worker [--sqlite]
grail generate job [--sqlite] PACKAGE NAME [ARGUMENT:TYPE ...] [--every SCHEDULE]
grail generate javascript
grail generate lexxy
grail generate browser [--sqlite]
grail generate stimulus NAME
grail generate live [--sqlite]
grail generate oauth [--sqlite]
grail generate mcp [--sqlite]
grail generate scaffold [--sqlite] [--in MODULE] [--under PARENT] NAME field[:type[:index|uniq]] ...
  types: string (default), text, integer, bigint, float, decimal, uuid, boolean, date, datetime, timestamp, references, belongs_to
grail generate controller NAME ACTION ...
grail generate controller NAME --json ACTION ...
grail generate controller PACKAGE/NAME [--base BASE] [--root] [ACTION ...] [--member PATH:METHOD ...] [--collection PATH:METHOD ...]
grail generate controller NAME --from TABLE [--under PARENT] [--only ACTION,...] COLUMN [COLUMN ...]
grail generate model [--sqlite] [--in MODULE] NAME [field:type ...]
grail generate copy SCOPE SOURCE
grail generate install [job] [cache] [cable] [mailbox] [oauth] [mcp]
grail generate install --sqlite job cache cable mailbox oauth mcp
grail generate revert VERSION [VERSION ...]
grail db:migrate [--version VERSION] [--scope SCOPE]
grail db:migrate:up|db:migrate:down --version VERSION
grail db:rollback|db:forward|db:migrate:redo [--step N]
grail db:migrate:status|db:version|db:check|db:abort_if_pending_migrations
grail db:create|db:drop|db:setup|db:prepare|db:reset|db:migrate:reset
grail db:backup [--sqlite FILE] NEW_FILE
grail db:seed [--path MIGRATION_DIRS]
grail db:schema:dump|db:schema:load
grail db:generate [--sqlite FILE] [--check]
grail db:inspect [--namespace public | --sqlite FILE]

PostgreSQL jobs
` + jobsUsage + "\n\n" + sqliteJobsUsage + `

Use --sqlite FILE for migrations, status, prepare, setup, seed, snapshots and records.
Otherwise set DATABASE_URL to a PostgreSQL URL, or PGDATABASE and PostgreSQL's other variables. GRAIL_ENV defaults to development.
Configure record packages in grail.json. The default is domain/records.gen.go.
Run grail generate NAME --help for what one writes, with an example.
Use --dump=false to skip automatic development snapshots and Go generation.`

func main() {
	if err := handOver(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), stopSignals()...)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, failure(err))
		os.Exit(1)
	}
}

// failure adds what the database said about a migration. Its detail can hold values of
// rows, so it's only for the terminal.
func failure(err error) string {
	if refused, ok := errors.AsType[*migrate.ScriptError](err); ok && refused.Detail != "" {
		return err.Error() + "\nDETAIL: " + refused.Detail
	}
	if refused, ok := errors.AsType[*pgconn.PgError](err); ok && refused.Code == "3D000" {
		return err.Error() + "\nRun grail db:prepare to create the database."
	}
	return err.Error()
}

type cli struct {
	buildLog io.Writer                  // Receives compiler errors. Nil writes to stderr.
	out      io.Writer                  // Receives what a generator says to do next. Nil writes to stdout.
	scan     func() (sourceTree, error) // Overrides reading the source files.
	env      map[string]string
	dir      string
	secret   string // Signs for a development app without its own key.
	trust    proxyTrust
}

// say prints a generator's advice after a blank line.
func (c cli) say(text string) {
	_, _ = fmt.Fprintln(c.output(), "\n"+text)
}

func (c cli) output() io.Writer {
	if c.out == nil {
		return os.Stdout
	}
	return c.out
}

func (c cli) getenv(key string) string {
	if c.env != nil {
		if v, ok := c.env[key]; ok {
			return v
		}
	}
	return os.Getenv(key)
}

func (c cli) path(rel string) string {
	if c.dir == "" || filepath.IsAbs(rel) {
		return rel
	}
	return filepath.Join(c.dir, rel)
}

func (c cli) environ() []string {
	env := os.Environ()
	for k, v := range c.env {
		env = append(env, k+"="+v)
	}
	return env
}

func run(ctx context.Context, args []string) error {
	return (cli{}).run(ctx, args)
}

func (c cli) run(ctx context.Context, args []string) error {
	for len(args) >= 2 && args[0] == "--sqlite" && args[1] == "--sqlite" {
		args = args[1:] // One from the caller and one from bin/grail.
	}
	if len(args) >= 2 && args[0] == "--sqlite" && args[1] == "new" {
		// New chooses the generated driver before the app has a database path.
		args = append([]string{"new", "--sqlite"}, args[2:]...)
	} else if len(args) > 0 && args[0] == "--sqlite" {
		args = args[1:]
		if c.getenv("GRAIL_SQLITE_PATH") == "" {
			path, err := sqlitefile.DefaultPath(c.getenv("GRAIL_ENV"))
			if err != nil {
				return err
			}
			env := make(map[string]string)
			maps.Copy(env, c.env)
			env["GRAIL_SQLITE_PATH"] = path
			c.env = env
		}
	}
	args, err := sqlitePosition(args)
	if err != nil {
		return err
	}
	if len(args) != 0 {
		c.dir, err = c.applicationRoot(args[0])
		if err != nil {
			return err
		}
	}
	err = c.command(ctx, args)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}

func (c cli) command(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Println(usage)
		return nil
	}
	switch args[0] {
	case "check":
		return c.checkDeploy(args[1:], os.Stdout)
	case "lint":
		return c.lint(args[1:], os.Stdin)
	case "fmt":
		return c.format(args[1:], os.Stdin, os.Stdout)
	case "new":
		return c.newApp(ctx, args[1:])
	case "server", "s":
		return c.server(ctx, args[1:])
	case "routes":
		return c.routes(ctx, args[1:], os.Stdout)
	}
	return c.projectCommand(ctx, args)
}

func (c cli) projectCommand(ctx context.Context, args []string) error {
	sqliteDefault := c.getenv("GRAIL_SQLITE_PATH")
	dir := c.path("db/migrate")
	if args[0] == "generate" || args[0] == "g" {
		return c.generateCommand(ctx, dir, sqliteDefault, args[1:])
	}
	if strings.HasPrefix(args[0], "jobs:") {
		if sqliteDefault != "" {
			return runSQLiteJobs(ctx, c.path(sqliteDefault), args, os.Stdout)
		}
		return jobs(ctx, c.databaseURL(), args, os.Stdout)
	}
	return c.databaseCommand(ctx, args, sqliteDefault, dir)
}

func (c cli) generateCommand(ctx context.Context, dir, sqliteDefault string, args []string) error {
	if text, done, err := generatorHelp(args); done {
		if err == nil {
			_, err = fmt.Fprintln(c.output(), text)
		}
		return err
	}
	if sqliteDefault != "" && len(args) > 0 && (len(args) < 2 || args[1] != "--sqlite") {
		switch args[0] {
		case "model", "migration", "scaffold", "controller", "install", "authentication", "accounts", "worker", "live", "oauth", "mcp", "job", "browser":
			args = append([]string{args[0], "--sqlite"}, args[1:]...)
		}
	}
	inApp := map[string]func(context.Context, string, []string) error{
		"authentication": c.authentication, "accounts": c.accounts, "worker": c.worker, "live": c.live, "oauth": c.oauth, "mcp": c.mcp, "job": c.job, "browser": c.browser,
	}
	if len(args) > 0 {
		if generate := inApp[args[0]]; generate != nil {
			return generate(ctx, dir, args[1:])
		}
		switch args[0] {
		case "controller":
			return c.controller(dir, args[1:])
		case "javascript":
			return c.javascript(args[1:])
		case "lexxy":
			return c.lexxy(args[1:])
		case "stimulus":
			return c.stimulus(args[1:])
		}
	}
	return c.generate(dir, args)
}

type dbOptions struct {
	cli
	op, namespace, sqliteFile, paths, schema, version string
	r                                                 migrate.Runner
	steps                                             int
	target                                            migrate.Version
	check, dump, quiet                                bool
}

func (c cli) databaseCommand(ctx context.Context, args []string, sqliteDefault, dir string) error {
	env, err := migrate.Environment(c.getenv("GRAIL_ENV"))
	if err != nil {
		return err
	}
	r := migrate.Runner{Connect: migratepg.Connect, URL: c.databaseURL(), Environment: env, Progress: os.Stdout}

	op := args[0]
	opts := dbOptions{cli: c, r: r, op: op, paths: dir, schema: c.path("db/schema.sql"), steps: 1, dump: env == "development"}
	flags := flag.NewFlagSet(op, flag.ContinueOnError)

	switch op {
	case "db:drop", "db:create", "db:reset", "db:migrate:reset":
	// These lifecycle commands operate on PostgreSQL databases.
	default:
		flags.StringVar(&opts.sqliteFile, "sqlite", sqliteDefault, "use a SQLite database file")
	}
	if op == "db:generate" {
		flags.BoolVar(&opts.check, "check", false, "fail if generated records are stale")
	}
	if op == "db:inspect" {
		flags.StringVar(&opts.namespace, "namespace", "public", "PostgreSQL schema")
	}
	if err = opts.registerFlags(flags); err != nil {
		return err
	}
	if err = parseFlags(flags, args[1:]); err != nil {
		return err
	}
	if sqliteDefault != "" && flags.Lookup("sqlite") == nil {
		if op == "db:create" {
			return errors.New("db:create is unavailable for SQLite. Run grail db:prepare, which makes the file too")
		}
		return fmt.Errorf("%s is unavailable for SQLite, where a database is one file. Stop the application, then move the file away. grail db:prepare makes a new one", op)
	}
	if op == "db:backup" {
		return opts.backupSQLite(ctx, flags.Args())
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(flags.Args(), " "))
	}
	err = opts.resolve(ctx, flags, sqliteDefault)
	// Migration and schema operations may parse the URL inside the driver.
	if _, ok := errors.AsType[*pgconn.ParseConfigError](err); ok {
		return errors.New("invalid DATABASE_URL")
	}
	return err
}

func (o *dbOptions) registerFlags(flags *flag.FlagSet) error {
	op := o.op
	var migrations, write, snapshot bool
	switch op {
	case "db:migrate", "db:migrate:up", "db:migrate:down", "db:migrate:redo", "db:rollback", "db:forward", "db:migrate:reset", "db:prepare", "db:setup", "db:reset":
		migrations, write, snapshot = true, true, true
	case "db:abort_if_pending_migrations", "db:check", "db:migrate:status", "db:version":
		migrations = true
	case "db:schema:load", "db:schema:dump":
		snapshot = true
	case "db:create", "db:drop", "db:generate", "db:inspect", "db:seed", "db:backup":
	default:
		return unknownCommand(op)
	}
	if migrations {
		flags.StringVar(&o.r.Scope, "scope", "", "migration scope")
	}
	if migrations || op == "db:seed" {
		flags.StringVar(&o.paths, "path", o.paths, "migration directories separated by the OS path separator")
	}
	if snapshot {
		flags.StringVar(&o.schema, "schema", o.schema, "schema snapshot")
	}
	if write || op == "db:schema:load" {
		flags.BoolVar(&o.dump, "dump", o.dump, "refresh development files")
	}
	if write {
		flags.BoolVar(&o.quiet, "quiet", false, "suppress progress")
	}
	switch op {
	case "db:migrate", "db:migrate:up", "db:migrate:down", "db:migrate:redo":
		flags.StringVar(&o.version, "version", "", "migration version or filename")
	}
	switch op {
	case "db:rollback", "db:forward", "db:migrate:redo":
		flags.IntVar(&o.steps, "step", 1, "number of migrations")
	}
	return nil
}

func (o dbOptions) resolve(ctx context.Context, flags *flag.FlagSet, sqliteDefault string) error {
	if handled, err := o.resolveSQLite(ctx, flags, sqliteDefault); handled || err != nil {
		return err
	}
	r := &o.r
	if o.quiet {
		r.Progress = io.Discard
	}
	defaultMigrations := o.path("db/migrate")
	for _, p := range filepath.SplitList(o.paths) {
		p = o.path(p)
		if _, err := os.Stat(p); os.IsNotExist(err) && p == defaultMigrations {
			continue
		}
		r.Sources = append(r.Sources, os.DirFS(p))
	}
	var v migrate.Version
	var err error
	if o.version != "" {
		var hasStep bool
		flags.Visit(func(f *flag.Flag) {
			if f.Name == "step" {
				hasStep = true
			}
		})
		if hasStep {
			return errors.New("specify either --version or --step")
		}
		v, err = migrate.ParseVersion(o.version)
		if err != nil {
			return err
		}
	}
	if r.URL == "" && r.SQLitePath == "" {
		return errors.New("DATABASE_URL or PGDATABASE is required")
	}
	if err := announceDatabase(os.Stderr, r.URL); err != nil {
		return err
	}
	o.target = v
	return o.execute(ctx)
}

func (o *dbOptions) resolveSQLite(ctx context.Context, flags *flag.FlagSet, sqliteDefault string) (bool, error) {
	if flags.Lookup("sqlite") == nil {
		return false, nil
	}
	fileSet, namespaceSet := sqliteDefault != "", false
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "sqlite":
			fileSet = true
		case "namespace":
			namespaceSet = true
		}
	})
	if !fileSet {
		return false, nil
	}
	if o.sqliteFile == "" || namespaceSet {
		return false, errors.New("--sqlite requires a file and cannot be combined with --namespace")
	}
	o.r.SQLitePath, o.r.URL = o.path(o.sqliteFile), ""
	if o.op == "db:inspect" || o.op == "db:generate" {
		return true, o.sqliteRecords(ctx, o.r.SQLitePath, o.op, o.check)
	}
	return false, nil
}

func (o dbOptions) execute(ctx context.Context) error {
	r, op, schema, dump, check, namespace := o.r, o.op, o.path(o.schema), o.dump, o.check, o.namespace

	switch op {
	case "db:create", "db:drop":
		return o.database(ctx, r, op)
	case "db:seed":
		return o.seed(ctx, r)
	case "db:inspect":
		return printSchema(ctx, r.URL, namespace)
	case "db:generate":
		return o.records(ctx, r.URL, check)
	case "db:schema:dump":
		return r.Dump(ctx, schema)
	case "db:schema:load":
		if err := r.Load(ctx, schema); err != nil {
			return err
		}
		if dump {
			return o.refreshRecords(ctx, r)
		}
		return nil
	case "db:abort_if_pending_migrations", "db:check":
		return r.Check(ctx)
	case "db:migrate:status", "db:version":
		return printStatus(ctx, r, op)
	default:
		if err := o.applyChanges(ctx, schema); err != nil || !dump {
			return err
		}
		return o.refreshSnapshot(ctx, schema)
	}
}

func (o dbOptions) applyChanges(ctx context.Context, schema string) error {
	r, op := o.r, o.op
	switch op {
	case "db:migrate:reset":
		if err := o.database(ctx, r, "db:reset"); err != nil {
			return err
		}
		return r.Migrate(ctx)
	case "db:setup", "db:reset", "db:prepare":
		if op == "db:reset" {
			if err := o.database(ctx, r, op); err != nil {
				return err
			}
		}
		if r.SQLitePath != "" {
			return o.prepareSQLite(ctx, r, schema)
		} else {
			return o.prepare(ctx, r, schema)
		}
	default:
		return o.migrate(ctx)
	}
}

func (o dbOptions) refreshSnapshot(ctx context.Context, schema string) error {
	r := o.r
	cfg, err := o.loadPackages()
	if err != nil {
		return err
	}
	initialized := false
	if cfg.SchemaDump == nil || *cfg.SchemaDump {
		if initialized, err = r.RefreshSnapshot(ctx, schema); err != nil {
			return fmt.Errorf("database updated, snapshot failed: %w", err)
		}
	} else if initialized, err = migrated(ctx, r); err != nil {
		return err
	}
	if !initialized {
		return nil
	}
	if err := o.refreshRecords(ctx, r); err != nil {
		if o.op == "db:rollback" || o.op == "db:migrate:down" {
			// Queries for the table that just went away can't be checked. That is
			// expected while someone edits its migration.
			fmt.Fprintf(os.Stderr, "The rollback worked. The generated Go files are unchanged, because they can't be generated from the database as it is now:\n\n  %v\n\nEdit the migration and run db:migrate. To roll back and migrate in one step, use db:migrate:redo. If the table is gone for good, remove its queries and run db:generate.\n", err)
			return nil
		}
		return fmt.Errorf("database updated, record generation failed: %w", err)
	}
	return nil
}

// migrated reports whether the database has tables to generate records from.
func migrated(ctx context.Context, r migrate.Runner) (bool, error) {
	if r.SQLitePath != "" {
		if _, err := os.Stat(r.SQLitePath); os.IsNotExist(err) {
			return false, nil
		}
	}
	files, err := r.Status(ctx)
	for _, file := range files {
		if file.Applied {
			return true, err
		}
	}
	return false, err
}

func printStatus(ctx context.Context, r migrate.Runner, op string) error {
	files, err := r.Status(ctx)
	if err != nil {
		return err
	}
	var current migrate.Version
	for _, f := range files {
		status := "down"
		if f.Applied {
			status = "up"
			current = f.Version
		}
		if f.Path == "" {
			f.Path = "NO FILE"
		}
		if op == "db:migrate:status" {
			fmt.Printf("%-4s %d %s\n", status, f.Version, f.Path)
		}
	}
	if op == "db:version" {
		fmt.Println(current)
	}
	return nil
}

func (o dbOptions) migrate(ctx context.Context) error {
	r, op, version, steps, v := o.r, o.op, o.version, o.steps, o.target
	switch op {
	case "db:migrate":
		if version == "" {
			return r.Migrate(ctx)
		}
		return r.To(ctx, v)
	case "db:migrate:up", "db:migrate:down":
		return o.migrateOne(ctx, v)
	case "db:rollback":
		return r.Rollback(ctx, steps)
	case "db:forward":
		return r.Forward(ctx, steps)
	case "db:migrate:redo":
		if version == "" {
			return r.Redo(ctx, steps)
		}
		return r.RedoVersion(ctx, v)
	default:
		return unknownCommand(op)
	}
}

func (c cli) refreshRecords(ctx context.Context, r migrate.Runner) error {
	if r.SQLitePath != "" {
		return c.sqliteRecords(ctx, r.SQLitePath, "db:generate", false)
	}
	return c.records(ctx, r.URL, false)
}

func (o dbOptions) migrateOne(ctx context.Context, v migrate.Version) error {
	if v == 0 {
		return errors.New("a positive --version is required")
	}
	if o.op == "db:migrate:up" {
		return o.r.Up(ctx, v)
	}
	return o.r.Down(ctx, v)

}

func closeResource(c io.Closer, result *error) {
	if err := c.Close(); err != nil {
		*result = errors.Join(*result, err)
	}
}
