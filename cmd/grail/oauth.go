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
	"maps"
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
	if checkErr := needsAuthentication(root, "oauth", r.Domain); checkErr != nil {
		return checkErr
	}
	installed, err := hasOAuth(root)
	if err != nil {
		return err
	}
	if installed {
		return c.upgradeOAuth(ctx, dir, root, r)
	}
	plans := map[string]string{
		filepath.Join(r.Domain, "oauth.go"):         "oauth_domain",
		filepath.Join(r.Domain, "oauth_test.go"):    "oauth_domain_test",
		"web/controllers/oauth_controller.go":       "oauth_controller",
		"web/controllers/api/controller.go":         "oauth_api",
		"web/controllers/api/account_controller.go": "oauth_account",
		"web/views/oauth/new.html.grail":            "oauth_new.html",
		"web/oauth.go":                              "oauth_routes",
		"web/oauth_test.go":                         "oauth_test",
		oauthClientCommand:                          "oauth_client",
	}
	maps.Copy(plans, connectedAppsFiles)
	files, err := r.renderResourceFiles(root, plans)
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

const connectedAppsController = "web/controllers/connected_apps_controller.go"

// documentNotes are what an older application changes before it lets in apps that describe
// themselves. It may have edited these files, so the guide has the code.
func documentNotes(approval, apps []byte) []string {
	const guide = " before you set ClientDocuments in oauth.Settings. See Upgrade the pages in https://pkg.go.dev/github.com/mbriggs/grail/oauth"
	var notes []string
	if bytes.Contains(approval, []byte(frameworkOAuth)) && !bytes.Contains(approval, []byte("oauth-ask")) {
		notes = append(notes, "change "+oauthController+" and its page"+guide)
	}
	if bytes.Contains(apps, []byte(`PathValue("id")`)) {
		notes = append(notes, "change "+connectedAppsController+", its page, route and test"+guide)
	}
	return notes
}

const oauthClientCommand = "cmd/create-oauth-client/main.go"

// These came after the first version, so an application with OAuth can lack them.
var connectedAppsFiles = map[string]string{
	connectedAppsController:                     "connected_apps_controller",
	"web/views/connected_apps/index.html.grail": "connected_apps.html",
	"web/connected_apps_test.go":                "connected_apps_test",
	"cmd/replace-oauth-secret/main.go":          "oauth_secret",
}

// hasOAuth reports whether an application has generated OAuth. It may have renamed some of
// the files since, and a file at one of these paths may be about something else.
func hasOAuth(root *os.Root) (bool, error) {
	for _, path := range []string{oauthController, oauthRoutesSource, oauthClientCommand} {
		src, err := readOptional(root, path)
		if err != nil || bytes.Contains(src, []byte(frameworkOAuth)) {
			return err == nil, err
		}
	}
	return false, nil
}

// upgradeOAuth adds what an application lacks that generated OAuth with an earlier
// version. It never brings back anything else, since the application may have moved or
// removed it.
func (c cli) upgradeOAuth(ctx context.Context, dir string, root *os.Root, r resource) error {
	// Code of the application's own at this path means a page of its own too.
	own, err := readOptional(root, connectedAppsController)
	if err != nil {
		return err
	}
	theirs := len(own) > 0 && !(bytes.Contains(own, []byte("func ConnectedApps(")) && bytes.Contains(own, []byte("func appsPath(")))
	groups := [][]wiredPage{{{r.upgradeClientCommand, oauthClientCommand,
		"to add apps with a secret, set Confidential, Machine or Introspects in the oauth.NewClient that it passes to AddClient"}}}
	if theirs {
		fmt.Println(connectedAppsController + " is the application's own, so its page stays as it is.")
	} else {
		groups = append(groups, connectedAppsPages...)
	}
	files := map[string][]byte{}
	for path, key := range connectedAppsFiles {
		if theirs && key != "oauth_secret" {
			continue
		}
		_, statErr := root.Lstat(path)
		if os.IsNotExist(statErr) {
			files[path], statErr = r.render(key)
		}
		if statErr != nil {
			return statErr
		}
	}
	update, notes, err := wireEach(root, groups)
	if err != nil {
		return err
	}
	approval, err := readOptional(root, oauthController)
	if err != nil {
		return err
	}
	notes = append(notes, documentNotes(approval, own)...)
	if err := c.addPackage(ctx, dir, root, "oauth", r.SQLite, files, update, notes); err != nil {
		return err
	}
	if len(files)+len(update.edits)+len(notes) == 0 {
		fmt.Println("This application has every file that generate oauth writes.")
	}
	fmt.Println("Run bin/grail db:prepare if there are new migrations.")
	return nil
}

// upgradeClientCommand replaces the first version of the command, unless someone changed it.
func (r resource) upgradeClientCommand(src []byte) ([]byte, error) {
	before, err := r.render("oauth_client.v1")
	if err != nil {
		return nil, err
	}
	if bytes.Contains(src, []byte(`"introspects"`)) {
		return src, nil
	}
	if !bytes.Equal(src, before) {
		return nil, nil
	}
	return r.render("oauth_client")
}

// The link needs the method, so they come together or not at all.
var connectedAppsPages = [][]wiredPage{{connectedAppsRoute}, {connectedAppsMethod, connectedAppsLink}}

const appsMethod = `
// AppsPath is where users see the apps they allowed, or empty if no app can connect.
func (*ApplicationController) AppsPath() string { return appsPath() }
`

// Lint wants a controller's methods in its own file.
var connectedAppsMethod = wiredPage{func(src []byte) ([]byte, error) {
	if bytes.Contains(src, []byte(") AppsPath() ")) {
		return src, nil
	}
	file, err := parser.ParseFile(token.NewFileSet(), applicationController, src, parser.SkipObjectResolution)
	if err != nil || !declaresApplicationController(file) || bytes.Contains(src, []byte("AppsPath")) {
		return nil, err
	}
	return append(bytes.Clone(src), appsMethod...), nil
}, applicationController, "add\n  " + strings.ReplaceAll(strings.TrimSpace(appsMethod), "\n", "\n  ")}

var connectedAppsRoute = wiredPage{insertOnce("controllers.ConnectedApps(", "", "\tweb.NewRoutes(mux).Resource(\"connected-apps\", controllers.ConnectedApps(app, server))\n", "\tweb.NewRoutes(mux).Resource(\"oauth/authorize\", controllers.OAuth(app, server))\n", ""),
	oauthRoutesSource, "in mountOAuth, add\n  web.NewRoutes(mux).Resource(\"connected-apps\", controllers.ConnectedApps(app, server))"}

const appsLink = `{% if view.AppsPath() != "" %}<p>{{ LinkTo("Connected apps", view.AppsPath()) }}</p>{% end %}`

const sessionPage = "web/views/session/show.html.grail"

// linkOnce puts a link above the button to sign out, unless the page has one.
func linkOnce(link string, present ...string) func([]byte) ([]byte, error) {
	return func(src []byte) ([]byte, error) {
		const signOut = `{{ ButtonTo("Sign out", "/session", method: "delete") }}`
		if slices.ContainsFunc(present, func(text string) bool { return bytes.Contains(src, []byte(text)) }) {
			return src, nil
		}
		if bytes.Count(src, []byte(signOut)) != 1 {
			return nil, nil
		}
		return bytes.Replace(src, []byte(signOut), []byte(link+"\n"+signOut), 1), nil
	}
}

var connectedAppsLink = wiredPage{linkOnce(appsLink, "AppsPath()", "/connected-apps"), sessionPage, "to link to the connected apps, add\n  " + appsLink}

// wireEach edits each group on its own, so a customized file gets a note while the others change.
func wireEach(root *os.Root, groups [][]wiredPage) (scaffoldUpdate, []string, error) {
	var all scaffoldUpdate
	var notes []string
	for _, group := range groups {
		update, note, err := wirePages(root, group)
		if err != nil {
			return all, nil, err
		}
		all.edits = append(all.edits, update.edits...)
		notes = append(notes, note...)
	}
	return all, notes, nil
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

func needsAuthentication(root *os.Root, feature, domain string) error {
	for _, path := range []string{"web/controllers/sessions_controller.go", domain + "/authentication.go"} {
		src, err := readOptional(root, path)
		if err != nil {
			return err
		}
		if len(src) == 0 {
			return errors.New(feature + " needs users who sign in. Run bin/grail generate authentication first")
		}
	}
	return nil
}

func oauthEdits(root *os.Root, domain string) (scaffoldUpdate, []string, error) {
	const queue = "job.MaintenancePoll(oauth.Sweep(db))"
	groups := [][]wiredPage{
		{connectedAppsMethod, connectedAppsLink},
		{{insertOnce("oauthRoutes(", "\tforms, err := registerResources(mux, app)\n", "\tif err = oauthRoutes(mux, public, app); err != nil {\n\t\treturn nil, err\n\t}\n", "", ""),
			"web/routes.go", "after app.Assets is set, add\n  if err = oauthRoutes(mux, public, app); err != nil { return nil, err }"}},
		{{disconnectIn("replace", "\t\tif _, err := Sessions.Where(Sessions.UserID.Eq(user.ID)).DeleteAll(ctx, tx); err != nil {\n\t\t\treturn err\n\t\t}\n", "err"),
			domain + "/passwords.go", "end connected apps with the user's sessions. After the user's row is written in the same transaction, add\n  if _, err := oauth.DisconnectUser(ctx, tx, user.ID); err != nil { return err }"}},
		{{addSweep, workerQueues, "to delete expired tokens, append " + queue + " to the runtime's Worker.Queues in cmd/worker/queues.go"}},
	}
	accounts, err := readOptional(root, domain+"/"+accountsSource)
	if err != nil {
		return scaffoldUpdate{}, nil, err
	}
	if bytes.Contains(accounts, []byte("func ChangePassword(")) {
		groups = append(groups, []wiredPage{{disconnectAccounts, domain + "/" + accountsSource, "end connected apps in ChangePassword. After the user's row is written in the same transaction, add\n  if _, err := oauth.DisconnectUser(ctx, tx, user.ID); err != nil { return NewSession{}, err }"}})
	}
	return wireEach(root, groups)
}

// disconnectAccounts makes a new password end connected apps, whichever generator ran first.
var disconnectAccounts = disconnectIn("ChangePassword", "\t\tuser.PasswordDigest = string(hash)\n", "NewSession{}, err")

// disconnectIn ends the user's connected apps in one function, after the given passage.
// A call in another function, or in a comment, doesn't count.
func disconnectIn(function, after, failure string) func([]byte) ([]byte, error) {
	return func(src []byte) ([]byte, error) {
		file, err := parser.ParseFile(token.NewFileSet(), "", src, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == function && callsMethod(fn, "DisconnectUser") {
				return src, nil
			}
		}
		name, err := namedImport(file, strings.Trim(frameworkOAuth, `"`))
		if err != nil {
			return nil, err
		}
		imported := ""
		if name == "" {
			name, imported = "oauth", frameworkOAuth
			if availableName(file, name) != name {
				return nil, nil
			}
		}
		return replaceOnce(src, after, after+"\t\tif _, err := "+name+".DisconnectUser(ctx, tx, user.ID); err != nil {\n\t\t\treturn "+failure+"\n\t\t}\n", imported)
	}
}

func callsMethod(fn *ast.FuncDecl, name string) bool {
	found := false
	ast.Inspect(fn, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			sel, ok := call.Fun.(*ast.SelectorExpr)
			found = found || ok && sel.Sel.Name == name
		}
		return !found
	})
	return found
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
