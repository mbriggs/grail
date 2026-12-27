package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const frameworkOAuth = `"github.com/mbriggs/grail/oauth"`

// oauth lets other apps act for users. Each edit stands alone, so a customized file
// gets a note while the others change.
func (c cli) oauth(ctx context.Context, dir string, args []string) (result error) {
	lite := slices.Equal(args, []string{"--sqlite"})
	if len(args) > 0 && !lite {
		return errors.New("usage: grail generate oauth [--sqlite]")
	}
	if err := c.checkBootDatabase(lite); err != nil {
		return err
	}
	r, err := c.authenticationResource(lite)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(c.path("."))
	if err != nil {
		return err
	}
	defer closeResource(root, &result)
	if checkErr := needsAuthentication(root, r.Domain); checkErr != nil {
		return checkErr
	}
	files, err := r.renderResourceFiles(root, map[string]string{
		filepath.Join(r.Domain, "oauth.go"):         "oauth_domain",
		filepath.Join(r.Domain, "oauth_test.go"):    "oauth_domain_test",
		"web/controllers/oauth_controller.go":       "oauth_controller",
		"web/controllers/api/controller.go":         "oauth_api",
		"web/controllers/api/account_controller.go": "oauth_account",
		"web/views/oauth/new.html.grail":            "oauth_new.html",
		"web/oauth.go":                              "oauth_routes",
		"web/oauth_test.go":                         "oauth_test",
		"cmd/create-oauth-client/main.go":           "oauth_client",
	})
	if err != nil {
		return err
	}
	update, notes, err := oauthEdits(root, r.Domain)
	if err != nil {
		return err
	}
	if err := c.addPackage(ctx, dir, root, "oauth", lite, files, update, notes); err != nil {
		return err
	}
	fmt.Println("Run bin/grail db:prepare, then set OAUTH_ISSUER to this application's public origin, such as https://shop.example.")
	fmt.Println("Every request under /api/ then needs a token. Declare your scopes in web/controllers/oauth_controller.go.")
	return nil
}

// addPackage installs a package's migrations, writes the files that use it, and prints
// what to do by hand. Copying the same migration again does nothing, so a failed run can
// repeat.
func (c cli) addPackage(ctx context.Context, dir string, root *os.Root, name string, lite bool, files map[string][]byte, update scaffoldUpdate, notes []string) error {
	packages := []string{name}
	if lite {
		packages = []string{"--sqlite", name}
	}
	if err := installMigrations(dir, packages); err != nil {
		return err
	}
	update.tidy = func() error { return c.tidyModule(ctx, c.path(".")) }
	if err := writeScaffold(root, "", files, update); err != nil {
		return err
	}
	for _, edit := range update.edits {
		fmt.Println("updated " + edit.path)
	}
	for _, note := range notes {
		fmt.Println(note)
	}
	return nil
}

func needsAuthentication(root *os.Root, domain string) error {
	for _, path := range []string{"web/controllers/sessions_controller.go", domain + "/authentication.go"} {
		src, err := readOptional(root, path)
		if err != nil {
			return err
		}
		if len(src) == 0 {
			return errors.New("oauth needs users who sign in. Run bin/grail generate authentication first")
		}
	}
	return nil
}

func oauthEdits(root *os.Root, domain string) (scaffoldUpdate, []string, error) {
	const disconnect = "if _, err := oauth.DisconnectUser(ctx, tx, user.ID); err != nil {\n\t\t\treturn err\n\t\t}"
	const queue = "job.MaintenancePoll(oauth.Sweep(db))"
	var all scaffoldUpdate
	var notes []string
	for _, page := range []wiredPage{
		{insertOnce("oauthRoutes(", "\tforms, err := registerResources(mux, app)\n", "\tif err = oauthRoutes(mux, public, app); err != nil {\n\t\treturn nil, err\n\t}\n", "", ""),
			"web/routes.go", "after app.Assets is set, add\n  if err = oauthRoutes(mux, public, app); err != nil { return nil, err }"},
		{insertOnce("oauth.DisconnectUser(", "", "\t\t"+disconnect+"\n", "\t\tif _, err := Sessions.Where(Sessions.UserID.Eq(user.ID)).DeleteAll(ctx, tx); err != nil {\n\t\t\treturn err\n\t\t}\n", frameworkOAuth),
			domain + "/passwords.go", "end connected apps with the user's sessions. After the user's row is written in the same transaction, add\n  if _, err := oauth.DisconnectUser(ctx, tx, user.ID); err != nil { return err }"},
		{addSweep, workerQueues, "to delete expired tokens, append " + queue + " to the runtime's Worker.Queues in cmd/worker/queues.go"},
	} {
		update, note, err := wirePages(root, []wiredPage{page})
		if err != nil {
			return all, nil, err
		}
		all.edits = append(all.edits, update.edits...)
		notes = append(notes, note...)
	}
	return all, notes, nil
}

// insertOnce adds code before or after a generated passage. It returns nil if the
// passage changed, and the source as it is if the code is already there.
func insertOnce(present, before, code, after, imported string) func([]byte) ([]byte, error) {
	return func(src []byte) ([]byte, error) {
		if bytes.Contains(src, []byte(present)) {
			return src, nil
		}
		place, text := before, code+before
		if before == "" {
			place, text = after, after+code
		}
		return replaceOnce(src, place, text, imported)
	}
}

func addSweep(src []byte) ([]byte, error) { return addMaintenance(src, "oauth", frameworkOAuth) }

// addMaintenance adds a package's cleanup to the worker's queues.
func addMaintenance(src []byte, name, imported string) ([]byte, error) {
	if bytes.Contains(src, []byte(name+".Sweep(")) {
		return src, nil
	}
	jobs, err := readJobs(src)
	if err != nil {
		return nil, err
	}
	if jobs.fn != nil {
		pkg, err := namedImport(jobs.file, "github.com/mbriggs/grail/job")
		if err != nil || pkg == "" {
			return nil, err
		}
		// The application may import this package already, or use its name for another.
		present, err := namedImport(jobs.file, strings.Trim(imported, `"`))
		if err != nil {
			return nil, err
		}
		if present != "" {
			name, imported = present, ""
		} else if availableName(jobs.file, name) != name {
			return nil, nil
		}
		const marker = "\t// grail:jobs\n"
		queues := jobs.runtime + ".Worker.Queues"
		return replaceOnce(src, marker, fmt.Sprintf("\t%[1]s = append(%[1]s, %[4]s.MaintenancePoll(%[2]s.Sweep(%[3]s)))\n", queues, name, jobs.db, pkg)+marker, imported)
	}
	poll := "\t\tjob.MaintenancePoll(" + name + ".Sweep(db)),\n"
	const list = "return job.Worker{Queues: []job.Poll{\n"
	if bytes.Contains(src, []byte(list)) {
		return replaceOnce(src, list, list+poll, imported)
	}
	return replaceOnce(src, "return job.Worker{}, nil", list+poll+"\t}}, nil", imported)
}

// replaceOnce changes one passage, and imports a package next to Grail's records.
func replaceOnce(src []byte, place, text, imported string) ([]byte, error) {
	const beside = "\t\"github.com/mbriggs/grail/record\"\n"
	source := string(src)
	if strings.Count(source, place) != 1 {
		return nil, nil
	}
	source = strings.Replace(source, place, text, 1)
	if imported != "" {
		if strings.Count(source, beside) != 1 {
			return nil, nil
		}
		source = strings.Replace(source, beside, "\t"+imported+"\n"+beside, 1)
	}
	return format.Source([]byte(source))
}
