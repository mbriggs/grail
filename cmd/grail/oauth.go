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
	packages := []string{"oauth"}
	if lite {
		packages = []string{"--sqlite", "oauth"}
	}
	// Copying the same migration again does nothing, so a failed run can repeat.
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
	fmt.Println("Run bin/grail db:prepare, then set OAUTH_ISSUER to this application's public origin, such as https://shop.example.")
	fmt.Println("Every request under /api/ then needs a token. Declare your scopes in web/controllers/oauth_controller.go.")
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
		{addSweep, workerQueues, "to delete expired tokens, add " + queue + " to the worker's Queues"},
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

func addSweep(src []byte) ([]byte, error) {
	if bytes.Contains(src, []byte("oauth.Sweep(")) {
		return src, nil
	}
	return replaceOnce(src, "return job.Worker{}, nil", "return job.Worker{Queues: []job.Poll{\n\t\tjob.MaintenancePoll(oauth.Sweep(db)),\n\t}}, nil", frameworkOAuth)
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
