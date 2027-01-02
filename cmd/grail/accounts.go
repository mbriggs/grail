package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
)

const accountsSource = "accounts.go"

const accountWorker = "cmd/worker/accounts.go"

const accountsLink = `<p>{{ LinkTo("Password and email address", "/account") }}</p>`

// accounts adds the pages that an account's owner needs to the generated sign-in. Sign-up
// stays off until the application turns it on.
func (c cli) accounts(ctx context.Context, dir string, args []string) (result error) {
	lite := slices.Equal(args, []string{"--sqlite"})
	if len(args) > 0 && !lite {
		return errors.New("usage: grail generate accounts [--sqlite]")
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
	if err = needsAuthentication(root, "accounts", r.Domain); err != nil {
		return err
	}
	files, err := r.accountFiles(root)
	if err != nil {
		return err
	}
	update, notes, err := c.accountEdits(root, files)
	if err != nil {
		return err
	}
	if err = r.accountRoutes(root, &update); err != nil {
		return err
	}
	silent, err := silentLayout(root)
	if err != nil {
		return err
	}
	update.tidy = func() error { return c.tidyModule(ctx, c.path(".")) }
	if err = withJobMigrations(dir, lite, func() error { return writeScaffold(root, "", files, update) }); err != nil {
		return err
	}
	for _, note := range notes {
		fmt.Println(note)
	}
	noteSilentLayout(silent)
	fmt.Println("Run bin/grail db:prepare, in case the job tables are older. People can change their password and email address at /account. The email needs RESET_KEY, RESET_ORIGIN and RESET_FROM, as password resets do.")
	fmt.Println("To let anyone sign up, set AllowSignUp in web/controllers/accounts_controller.go and link to /account/new.")
	return nil
}

func (r resource) accountFiles(root *os.Root) (map[string][]byte, error) {
	plans := map[string]string{
		filepath.Join(r.Domain, accountsSource):        "accounts",
		filepath.Join(r.Domain, "accounts_test.go"):    "accounts_domain_test",
		filepath.Join(r.Domain, "account_mail_job.go"): "account_mail_job",
		accountWorker:                            "account_worker",
		"web/controllers/accounts_controller.go": "accounts_controller",
		"web/accounts_test.go":                   "accounts_test",
		"web/views/accounts/new.html.grail":      "accounts_new.html",
		"web/views/accounts/show.html.grail":     "accounts_show.html",
		"web/views/accounts/confirm.html.grail":  "accounts_confirm.html",
	}
	for _, mail := range []string{"confirm", "taken", "moved"} {
		for _, format := range []string{"html", "text"} {
			plans[filepath.Join(r.Domain, "account_mailer", mail+"."+format+".grail")] = "account_" + mail + "_mail." + format
		}
	}
	files, err := r.renderResourceFiles(root, plans)
	if err != nil {
		return nil, err
	}
	connected, err := hasOAuth(root)
	if err != nil || !connected {
		return files, err
	}
	path := filepath.Join(r.Domain, accountsSource)
	files[path], err = disconnectAccounts(files[path])
	return files, err
}

// accountRoutes mounts the pages in web/resources.go.
func (r resource) accountRoutes(root *os.Root, update *scaffoldUpdate) error {
	const path = "web/resources.go"
	var src []byte
	name := "accounts"
	for _, source := range []string{"web/routes.go", path} {
		var err error
		if src, err = readOptional(root, source); err != nil {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), source, src, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		if route := accountRoute(file); route != "" {
			return fmt.Errorf("%s already handles %s. Move it before you generate pages at /account", source, route)
		}
		name = availableName(file, name)
	}
	var err error
	update.path = path
	update.routes, err = r.insertRoutes(src, "", fmt.Sprintf(`%[1]s, accountsErr := controllers.Accounts(application(db))
	if accountsErr != nil { return web.FormProtection{}, accountsErr }
	web.NewRoutes(mux).Resource("account", %[1]s)`, name))
	return err
}

var accountPattern = regexp.MustCompile(`^(?:[A-Z]+ )?/account(?:/.*)?$`)

// accountRoute finds a route that the generated pages would collide with.
func accountRoute(file *ast.File) (route string) {
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		text, ok := call.Args[0].(*ast.BasicLit)
		if !ok || text.Kind != token.STRING {
			return true
		}
		if value, err := strconv.Unquote(text.Value); err == nil && (value == "account" || accountPattern.MatchString(value)) {
			route = value
		}
		return route == ""
	})
	return route
}

// accountEdits wires the files that the application may have changed. An application without
// the generated worker registers the job where it runs its others.
func (c cli) accountEdits(root *os.Root, files map[string][]byte) (scaffoldUpdate, []string, error) {
	worker, err := readOptional(root, workerMain)
	if err != nil {
		return scaffoldUpdate{}, nil, err
	}
	register := "to send the emails, add the handlers that accountMail(db, mail) returns to the job.Runtime's Handlers, and check its error"
	add := addAccountMail
	if len(worker) == 0 {
		delete(files, accountWorker)
		register = "to send the emails, add the Handler of domain.AccountMailer to your worker"
	}
	if len(worker) == 0 || !c.runsRuntime(worker) {
		register += ". Your worker has to call Run on a job.Runtime"
		add = func([]byte) ([]byte, error) { return nil, nil }
	}
	const reset = "\t\t\"Password reset\": func() (mailer.Message, error) { return domain.PasswordPreview(files) },\n"
	preview := func(title, name string) string {
		return fmt.Sprintf("\t\t%q: func() (mailer.Message, error) { return domain.AccountPreview(files, %q) },\n", title, name)
	}
	previews := preview("Confirm an address", "confirm") + preview("Address taken", "taken") + preview("Address changed", "moved")
	return wireEach(root, [][]wiredPage{
		{{linkOnce(accountsLink, `"/account"`), sessionPage, "to link to the new page, add\n  " + accountsLink}},
		{{add, workerQueues, register}},
		{{insertOnce("domain.AccountPreview(", "", previews, reset, ""), "cmd/mailers/main.go", "to preview the emails, add domain.AccountPreview(files, \"confirm\"), and the same for taken and moved"}},
	})
}

// addAccountMail registers the job in cmd/worker/queues.go.
func addAccountMail(src []byte) ([]byte, error) {
	if bytes.Contains(src, []byte("accountMail(")) {
		return src, nil
	}
	jobs, err := readJobs(src)
	if err != nil || jobs.fn == nil || !standardQueues(scaffoldUpdate{}, map[string][]byte{workerQueues: src}) {
		return nil, err
	}
	const marker = "\t// grail:jobs\n"
	mail := jobs.fn.Type.Params.List[1].Names[0].Name
	if mail == "_" {
		return nil, nil
	}
	return replaceOnce(src, marker, fmt.Sprintf("\t%[4]s, err := accountMail(%[2]s, %[3]s)\n\tif err != nil {\n\t\treturn %[1]s, err\n\t}\n\t%[1]s.Handlers = append(%[1]s.Handlers, %[4]s...)\n", jobs.runtime, jobs.db, mail, availableName(jobs.file, "accounts"))+marker, "")
}
