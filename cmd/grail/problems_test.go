package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func bareApp(t *testing.T) cli {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/blog\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return cli{dir: dir, env: map[string]string{}}
}

func TestGeneratorProblems(t *testing.T) {
	app := bareApp(t)
	for _, test := range []struct{ want, args string }{
		{"Did you mean string?", "scaffold Post title:strng"},
		{"no form field for the type json. Use string, text,", "scaffold Post title:json"},
		{"no column has the type money. Use bigint,", "migration AddPriceToPosts price:money"},
		{"the column title is there twice", "scaffold Post title:string title:text"},
		{"every new table has id, created_at and updated_at", "scaffold Post id:integer"},
		{`"Big" can't be a column's name`, "scaffold Post Big:string"},
		{"Post needs at least one field", "scaffold Post"},
		{"name one record, such as Post", "scaffold Posts title:string"},
		{`"bad-name" can't be a record's name`, "scaffold bad-name title:string"},
		{"grail generate scaffold ", "scaffold"},
		{"change_posts doesn't name a table", "migration ChangePosts body:text"},
		{"a job needs a package and a name", "job domain"},
		{"job has no flag --ever", "job domain Send --ever day"},
		{`"bad-name" can't be a job's name`, "job domain bad-name"},
		{"--every is there twice", "job domain Send --every a --every b"},
		{"unknown migration package \"jb\". Did you mean job?", "install jb"},
		{"Use cable, cache,", "install --sqlite"},
		{"hasn't been generated yet", "controller Posts --from posts title"},
	} {
		err := app.run(t.Context(), append([]string{"g"}, strings.Fields(test.args)...))
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("g %s: %v, want %q", test.args, err, test.want)
		}
	}
	if err := newApp(t.Context(), []string{"shop", "--module", "example.com/shop"}); err == nil || err.Error() != "put --module before the directory" {
		t.Error(err)
	}
}

func TestFailureNamesTheNextCommand(t *testing.T) {
	err := fmt.Errorf("connect: %w", &pgconn.PgError{Code: "3D000", Message: "no database"})
	if got := failure(err); !strings.HasSuffix(got, "\nRun grail db:prepare to create the database.") {
		t.Error(got)
	}
	if got := unknownCommand("db:migrat").Error(); !strings.Contains(got, "Did you mean db:migrate?") || strings.Count(got, "\n") > 0 {
		t.Error(got)
	}
	if got := unknownCommand("db:rolback").Error(); !strings.Contains(got, "Did you mean db:rollback?") {
		t.Error(got)
	}
	if got := unknownCommand("frobnicate").Error(); !strings.Contains(got, usage) {
		t.Error(got)
	}
}

func TestHelpIsPrintedOnce(t *testing.T) {
	original := os.Stderr
	defer func() { os.Stderr = original }()
	file, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	os.Stderr = file
	err = bareApp(t).run(t.Context(), []string{"fmt", "--help"})
	os.Stderr = original
	text, readErr := os.ReadFile(file.Name())
	if err != nil || readErr != nil || strings.Count(string(text), "Usage of grail fmt:") != 1 {
		t.Errorf("%v, %v, %q", err, readErr, text)
	}
}

func TestMissingRecordsAreExplained(t *testing.T) {
	app := bareApp(t)
	const notFound = "example.com/blog/web imports\n\texample.com/blog/domain: cannot find module"
	if got := app.ungenerated("example.com/blog", notFound); !strings.Contains(got, "domain/records.gen.go hasn't been generated yet") {
		t.Error(got)
	}
	if got := app.ungenerated("example.com/blog", "proxy.golang.org: no route to host"); got != "" {
		t.Error("blamed the records for another failure:", got)
	}
}

func TestFieldHint(t *testing.T) {
	app := bareApp(t)
	if got := app.fieldHint("add_body_to_posts", []string{"body:text"}, false); got != "" {
		t.Error("no form to change:", got)
	}
	if err := os.MkdirAll(app.path("domain/post"), 0o750); err != nil {
		t.Fatal(err)
	}
	const input = "package post\n\ntype Input struct {\n\tTitle string\n}\n\nfunc (in Input) Validate() {}\n\nfunc (in Input) apply(row domain.Post) domain.Post {\n\treturn row\n}\n"
	if err := os.WriteFile(app.path("domain/post/input.go"), []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, fields, want string
		lite               bool
	}{
		{"add_body_to_posts", "body:text", "    Body *string `form:\"body\" label:\"Body\" control:\"textarea\"`\n", false},
		{"add_body_to_posts", "body:text", "    row.Body = in.Body\n", false},
		{"add_body_to_posts", "", "", false},
		{"add_views_to_posts", "views:integer", "Views *int32 ", false},
		{"add_views_to_posts", "views:integer", "Views *int64 ", true},
		{"add_on_to_posts", "on:date", `Import "time" there.`, false},
		{"add_shown_to_posts", "shown:boolean", "    Shown bool `form:", false},
		{"add_shown_to_posts", "shown:boolean", "Before you run the migration:\n  Add NOT NULL DEFAULT false to shown", true},
		{"add_tag_to_posts", "slug:string:uniq tag:references", "leave out NOT NULL for tag_id until each has a value", false},
		{"add_slug_to_posts", "slug:string:uniq", "A form that edits slug also has to refuse", false},
		{"add_note_to_posts", "role:string note:string", "    Note *string ", false},
		{"add_validate_to_posts", "validate:string", "", false},
		{"add_title_to_posts", "title:string", "", false},
		{"add_data_to_posts", "data:jsonb", "", false},
		{"remove_body_from_posts", "body:text", "", false},
		{"add_role_to_posts", "role:string", "", false},
		{"add_lock_version_to_posts", "lock_version:integer", "", false},
		{"add_body_to_pages", "body:text", "", false},
	} {
		got := app.fieldHint(test.name, strings.Fields(test.fields), test.lite)
		if (got == "") != (test.want == "") || !strings.Contains(got, test.want) {
			t.Errorf("%s %s: %q, want %q", test.name, test.fields, got, test.want)
		}
	}

	var out bytes.Buffer
	app.out = &out
	if err := app.run(t.Context(), []string{"g", "migration", "AddBodyToPosts", "body:text"}); err != nil || !strings.Contains(out.String(), "domain/post/input.go") {
		t.Error(err, out.String())
	}
}
