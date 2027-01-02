package main

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jinzhu/inflection"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/internal/mcpdb"
	"github.com/mbriggs/grail/internal/naming"
	"github.com/mbriggs/grail/job"
	"github.com/mbriggs/grail/mailbox"
	"github.com/mbriggs/grail/mailer/deliveries"
	"github.com/mbriggs/grail/migrate"
	"github.com/mbriggs/grail/oauth"
)

var (
	identifier = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)
	alter      = regexp.MustCompile(`^(add_.+_to|remove_.+_from)_(.+)$`)
)

func quote(name string) string { return pgx.Identifier{name}.Sanitize() }

var columnTypes = map[string]string{
	"string": "text", "text": "text", "integer": "integer", "bigint": "bigint", "decimal": "numeric", "float": "double precision",
	"boolean": "boolean", "binary": "bytea", "date": "date", "time": "time", "datetime": "timestamptz", "timestamp": "timestamp",
	"timestamptz": "timestamptz", "uuid": "uuid", "json": "json", "jsonb": "jsonb", "inet": "inet", "numeric": "numeric",
}

func generate(dir string, args []string) error {
	return (cli{}).generate(dir, args)
}

func (c cli) generate(dir string, args []string) error {
	if len(args) > 0 && args[0] == "copy" {
		if len(args) != 3 {
			return fmt.Errorf("usage: grail generate copy SCOPE SOURCE")
		}
		paths, err := migrate.Copy(dir, args[1], os.DirFS(c.path(args[2])))
		for _, p := range paths {
			fmt.Println(p)
		}
		return err
	}
	if len(args) < 2 {
		kind := "migration"
		if len(args) == 1 {
			kind = args[0]
		}
		return missingName(kind)
	}
	if args[0] == "install" {
		return installMigrations(dir, args[1:])
	}
	if args[0] == "revert" {
		return revertMigrations(dir, args[1:])

	}
	return c.generateMigration(dir, args)
}

func (c cli) generateMigration(dir string, args []string) error {
	dialect := postgresDDL
	sqlite := args[1] == "--sqlite"
	if sqlite {
		if len(args) < 3 {
			return missingName(args[0])
		}
		dialect = sqliteDDL
		args = append([]string{args[0]}, args[2:]...)
	}
	if args[0] == "scaffold" {
		return c.scaffold(dir, args[1:], sqlite)
	}
	if args[0] == "model" {
		return c.model(dir, args[1:], dialect)
	}
	if args[0] != "migration" {
		return fmt.Errorf("unknown generator %q", args[0])
	}
	name := naming.Snake(args[1])
	up, down, err := dialect.columns(name, args[2:], false)
	if err != nil {
		return err
	}
	p, err := migrate.Create(dir, name, up, down)
	if err != nil {
		return err
	}
	fmt.Println(p)
	if hint := c.fieldHint(name, args[2:], sqlite); hint != "" {
		c.say(hint)
	}
	return nil
}

const prepareNext = "Run grail db:prepare to create the table and its Go types."

func missingName(kind string) error {
	return fmt.Errorf("say what to generate\n\n%s", strings.Join(generatorUsage(kind), "\n"))
}

// model writes the migration for a new table, and puts the table in a module.
func (c cli) model(dir string, args []string, dialect ddl) (result error) {
	module, args, err := moduleArgs("model", args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return errors.New("missing model name")
	}
	table := inflection.Plural(naming.Snake(args[0]))
	up, down, err := dialect.columns("create_"+table, args[1:], false)
	if err != nil {
		return err
	}
	if module != "" && strings.HasPrefix(table, "join_table_") {
		return errors.New("--in doesn't know the name of a join table. List it in grail.json yourself")
	}
	if module == "" {
		p, createErr := migrate.Create(dir, "create_"+table, up, down)
		if createErr == nil {
			fmt.Println(p)
		}
		return createErr
	}
	_, edit, err := c.inModule(module, table, dir)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(c.path("."))
	if err != nil {
		return err
	}
	defer closeResource(root, &result)
	migration, err := createMigration(root, dir, "create_"+table, up, down)
	if err != nil {
		return err
	}
	if err := writeScaffold(root, migration, nil, scaffoldUpdate{edits: edit.list()}); err != nil {
		return err
	}
	c.say(prepareNext)
	return nil
}

func installMigrations(dir string, args []string) error {
	paths, err := copyMigrations(dir, args)
	for _, path := range paths {
		fmt.Println(path)
	}
	return err
}

func copyMigrations(dir string, args []string) ([]string, error) {
	capture := deliveries.Migrations()
	packages := map[string]fs.FS{"job": job.Migrations(), "mailbox": mailbox.Migrations(), "cache": cache.Migrations(), "cable": cable.Migrations(), "oauth": oauth.Migrations(), "mcp": mcpdb.Postgres()}
	if args[0] == "--sqlite" {
		if len(args) < 2 {
			args = append(args, "")
		}
		capture = deliveries.SQLiteMigrations()
		packages = map[string]fs.FS{"job": job.SQLiteMigrations(), "mailbox": mailbox.SQLiteMigrations(), "cable": cable.SQLiteMigrations(), "cache": cache.SQLiteMigrations(), "oauth": oauth.SQLiteMigrations(), "mcp": mcpdb.SQLite()}
		args = args[1:]
	}
	var selected []migrate.Package
	for _, pkg := range args {
		if packages[pkg] == nil {
			return nil, fmt.Errorf("unknown migration package %q. %s", pkg, suggest(pkg, slices.Sorted(maps.Keys(packages))))
		}
		selected = append(selected, migrate.Package{Scope: pkg, Source: packages[pkg]})
		if pkg == "job" {
			// Keep existing .job.sql identities when upgrading generated apps.
			selected = append(selected, migrate.Package{Scope: pkg, Source: capture})
		}
	}
	return migrate.CopyPackages(dir, selected...)
}

func migrationSQL(name string, fields []string) (string, string, error) {
	return postgresDDL.columns(name, fields, false)
}

type ddl struct {
	types                    map[string]string
	id, reference, timestamp string
	dropIndexBeforeColumn    bool
}

var postgresDDL = ddl{columnTypes, "bigint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY", "bigint", "timestamptz", false}
var sqliteDDL = ddl{map[string]string{
	"string": "TEXT", "text": "TEXT", "integer": "INTEGER", "bigint": "INTEGER", "decimal": "TEXT", "numeric": "NUMERIC", "uuid": "TEXT",
	"float": "REAL", "real": "REAL", "boolean": "BOOLEAN", "binary": "BLOB", "blob": "BLOB", "date": "DATE", "datetime": "DATETIME", "timestamp": "TIMESTAMP",
}, "INTEGER PRIMARY KEY AUTOINCREMENT", "INTEGER", "DATETIME", true}

func (d ddl) columns(name string, fields []string, required bool) (string, string, error) {
	table, create := strings.CutPrefix(name, "create_")
	remove := strings.HasPrefix(name, "remove_")
	join := strings.HasPrefix(name, "create_join_table_")
	switch {
	case join:
		if len(fields) != 2 {
			return "", "", fmt.Errorf("join tables require two table names")
		}
		tables := []string{inflection.Plural(inflection.Singular(naming.Snake(fields[0]))), inflection.Plural(inflection.Singular(naming.Snake(fields[1])))}
		slices.Sort(tables)
		table = strings.Join(tables, "_")
		fields = []string{inflection.Singular(tables[0]) + ":references", inflection.Singular(tables[1]) + ":references"}
	case !create:
		if len(fields) == 0 {
			return "", "", nil
		}
		m := alter.FindStringSubmatch(name)
		if m == nil {
			return "", "", fmt.Errorf("%s doesn't name a table. Call it AddFieldToPosts or RemoveFieldFromPosts, or leave out the columns and write the SQL yourself", name)
		}
		table = m[2]
	}

	if !identifier.MatchString(table) {
		return "", "", fmt.Errorf("invalid table %q", table)
	}
	return d.tableChanges(table, fields, required, create, join, remove)
}

func (d ddl) tableChanges(table string, fields []string, required, create, join, remove bool) (string, string, error) {
	var columns, up, down, indexes, dropIndexes []string
	seen := map[string]bool{}
	if create && !join {
		columns = append(columns, "id "+d.id)
		seen["id"], seen["created_at"], seen["updated_at"] = true, true, true
	}
	for _, field := range fields {
		col, typ, idx, err := d.columnType(field, required)
		if err != nil {
			return "", "", err
		}
		if err = d.fieldProblem(field, col, typ, seen[col], create && !join); err != nil {
			return "", "", err
		}
		seen[col] = true
		def := quote(col) + " " + typ
		if create {
			columns = append(columns, def)
		} else {
			up = append(up, "ALTER TABLE "+quote(table)+" ADD COLUMN "+def+";")
			down = append(down, "ALTER TABLE "+quote(table)+" DROP COLUMN "+quote(col)+";")
		}
		if idx == "" {
			continue
		}
		index, statement, err := indexStatement(table, col, idx)
		if err != nil {
			return "", "", err
		}
		if d.dropIndexBeforeColumn && !create {
			dropIndexes = append(dropIndexes, "DROP INDEX "+quote(index)+";")
		}
		indexes = append(indexes, statement)
	}
	if create {
		columns = d.finishColumns(columns, fields, join)
		up = []string{"CREATE TABLE " + quote(table) + " (\n    " + strings.Join(columns, ",\n    ") + "\n);"}
		down = []string{"DROP TABLE " + quote(table) + ";"}
	}
	up = append(up, indexes...)
	slices.Reverse(down)
	down = append(dropIndexes, down...)
	if remove {
		up, down = down, up
	}
	return strings.Join(up, "\n"), strings.Join(down, "\n"), nil
}

// Migrations and scaffolds use the same physical column and index policy.
func splitColumn(field string) (string, string, string, error) {
	col, spec, typed := strings.Cut(field, ":")
	if !typed && col != "" {
		return col, "string", "", nil
	}
	kind, idx, indexed := strings.Cut(spec, ":")
	if col == "" || kind == "" || indexed && idx != "index" && idx != "uniq" {
		return "", "", "", fmt.Errorf("invalid field %q, expected name:type[:index|uniq]", field)
	}
	if kind == "references" || kind == "belongs_to" {
		if idx == "" {
			idx = "index"
		}
		return col + "_id", "references", idx, nil
	}
	return col, kind, idx, nil
}

func (d ddl) columnType(field string, required bool) (string, string, string, error) {
	col, kind, idx, err := splitColumn(field)
	if err != nil {
		return "", "", "", err
	}
	typ := d.types[kind]
	if kind == "references" {
		parent := strings.TrimSuffix(col, "_id")
		typ = d.reference + " NOT NULL REFERENCES " + quote(inflection.Plural(parent)) + " (id)"
	} else if typ != "" && required {
		typ += " NOT NULL"
		// Every version is an int64 in Go, so forms and saves look the same on
		// both databases.
		if lockVersion(field) {
			typ = d.types["bigint"] + " NOT NULL DEFAULT 0"
		}
	}
	return col, typ, idx, nil
}

func lockVersion(field string) bool {
	return field == "lock_version:integer" || field == "lock_version:bigint"
}

func indexStatement(table, col, idx string) (string, string, error) {
	unique := ""
	switch idx {
	case "uniq":
		unique = "UNIQUE "
	case "index":
	default:
		return "", "", fmt.Errorf("invalid index %q", idx)
	}
	index := "index_" + table + "_on_" + col
	if len(index) > 63 {
		return "", "", fmt.Errorf("index name too long: %s", index)
	}
	return index, "CREATE " + unique + "INDEX " + quote(index) + " ON " + quote(table) + " (" + quote(col) + ");", nil
}

func (d ddl) finishColumns(columns, fields []string, join bool) []string {
	if join {
		columns = append(columns, "PRIMARY KEY ("+quote(strings.Split(fields[0], ":")[0]+"_id")+", "+quote(strings.Split(fields[1], ":")[0]+"_id")+")")
	} else {
		columns = append(columns, "created_at "+d.timestamp+" NOT NULL", "updated_at "+d.timestamp+" NOT NULL")
	}
	return columns
}

func revertMigrations(dir string, args []string) error {
	var versions []migrate.Version
	for _, arg := range args {
		if arg == "--sqlite" {
			continue
		}
		v, err := migrate.ParseVersion(arg)
		if err != nil {
			return err
		}
		versions = append(versions, v)
	}
	path, err := migrate.Revert(dir, versions...)
	if err == nil {
		fmt.Println(path)
	}
	return err
}
