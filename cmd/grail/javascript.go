package main

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

//go:embed javascript
var javascriptFiles embed.FS

const (
	turboAsset      = "web/assets/turbo.min.js"
	applicationJS   = "web/assets/application.js"
	importmapSource = "web/importmap.go"
	importmapTag    = `{{ ImportmapTags() }}`
	// Earlier versions installed this tag in the layout.
	javascriptTag   = `<script type="module" src="{{ view.Assets.Path("application.js") }}"></script>`
	javascriptPlace = `{{ StylesheetLinkTag("app.css") }}`
	// Earlier versions wrote the stylesheet out.
	stylesheetTag = `<link rel="stylesheet" href="{{ view.Assets.Path("app.css") }}">`
)

// Install Turbo, Stimulus and the Action Cable client as application files.
// Everything is checked before the first write.
func (c cli) javascript(args []string) (result error) {
	if len(args) != 0 {
		return errors.New("usage: grail generate javascript")
	}
	root, err := os.OpenRoot(c.path("."))
	if err != nil {
		return err
	}
	defer closeResource(root, &result)
	files, notes, err := javascriptPlan(root)
	if err != nil {
		return err
	}
	update, manual, err := wirePages(root, javascriptPages)
	if err != nil {
		return err
	}
	conflict, err := pinsConflict(root)
	if err != nil {
		return err
	}
	if conflict != "" && len(update.edits) != 0 {
		// Routes that name the wrong pins would not compile.
		update, manual = scaffoldUpdate{}, append([]string{conflict}, manualSteps()...)
	}
	if conflict != "" {
		delete(files, importmapSource)
	}
	edit, note, err := upgradeApplicationJS(root, len(manual) == 0)
	if err != nil {
		return err
	}
	update.edits = append(update.edits, edit...)
	notes = append(append(notes, manual...), note...)
	if err := writeScaffold(root, "", files, update); err != nil {
		return err
	}
	for _, edit := range update.edits {
		fmt.Println("updated " + edit.path)
	}
	if len(files)+len(update.edits)+len(notes) == 0 {
		fmt.Println("JavaScript is already installed.")
	}
	for _, note := range notes {
		fmt.Println(note)
	}
	return nil
}

// An installed bundle belongs to the application. Never replace it silently,
// since its pages may depend on that version.
func javascriptPlan(root *os.Root) (map[string][]byte, []string, error) {
	files := map[string][]byte{}
	for _, name := range []string{
		"turbo.min.js", "turbo.LICENSE.txt", "stimulus.min.js", "stimulus-loading.js", "stimulus.LICENSE.txt",
		"live.js", "application.js", "controllers/application.js", "controllers/index.js", "importmap.go.txt",
	} {
		want, err := javascriptFiles.ReadFile("javascript/" + name)
		if err != nil {
			return nil, nil, err
		}
		target := path.Join("web/assets", name)
		if name == "importmap.go.txt" {
			target = importmapSource
		}
		got, err := root.ReadFile(target)
		library, _, vendored := strings.Cut(name, ".")
		library, _, _ = strings.Cut(library, "-")
		switch {
		case os.IsNotExist(err):
			files[target] = want
		case err != nil:
			return nil, nil, err
		case vendored && (library == "turbo" || library == "stimulus") && !bytes.Equal(got, want):
			return nil, nil, fmt.Errorf("%[1]s differs from this version of Grail. To replace it, delete %[3]s and web/assets/%[2]s.LICENSE.txt and run this command again", target, library, strings.Replace(target, ".LICENSE.txt", ".min.js", 1))
		}
	}
	var notes []string
	own, err := root.ReadFile(applicationJS)
	if err == nil && !bytes.Contains(own, []byte("turbo")) {
		notes = append(notes, applicationJS+" already exists. To load Turbo there and keep whole-page navigation, add\n"+
			`  import {Turbo} from "@hotwired/turbo-rails"`+"\n  Turbo.session.drive = false")
	}
	return files, notes, nil
}

type wiredPage struct {
	edit         func([]byte) ([]byte, error)
	path, manual string
}

var javascriptPages = []wiredPage{
	{addImportmap, "web/routes.go", "mount the assets on GET /assets/{name...}. After app.Assets is set, add\n" +
		"  app.Importmap, err = web.NewImportmap(assets, pins)\n  if err != nil { return nil, err }\n" +
		`and in the web.ScriptPolicy, if the app has one, Scripts: []string{"/assets/"} and Importmap: app.Importmap`},
	{addImportmapTag, "web/views/layouts/application.html.grail", "then add " + importmapTag + " to the head, in place of any tag for application.js"},
}

func manualSteps() []string {
	var steps []string
	for _, page := range javascriptPages {
		steps = append(steps, "in "+page.path+", "+page.manual)
	}
	return steps
}

// pinsConflict explains why the generated routes cannot use the name pins.
func pinsConflict(root *os.Root) (string, error) {
	sources, err := fs.Glob(root.FS(), "web/*.go")
	if err != nil {
		return "", err
	}
	declared, installed := "", false
	for _, name := range sources {
		src, err := root.ReadFile(name)
		if err != nil {
			return "", err
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
		if err != nil {
			return "", err
		}
		installed = installed || name == importmapSource
		if file.Scope.Lookup("pins") != nil { //nolint:staticcheck // Package scope alone is enough here.
			declared = name
		}
	}
	switch {
	case installed && declared == "":
		return importmapSource + " already exists without a pins variable. Add one of type web.Pins there", nil
	case !installed && declared != "":
		return declared + " already declares pins. Build a web.Pins under another name and use it below", nil
	}
	return "", nil
}

// The pages depend on each other. The layout, for example, fails without the map
// in the routes. Change all or none, and print the missing steps for a customized app.
func wirePages(root *os.Root, pages []wiredPage) (scaffoldUpdate, []string, error) {
	var update scaffoldUpdate
	var manual []string
	customized := false
	for _, page := range pages {
		before, err := root.ReadFile(page.path)
		if os.IsNotExist(err) {
			customized = true
			manual = append(manual, page.path+" is missing: in the file you use instead, "+page.manual)
			continue
		}
		if err != nil {
			return update, nil, err
		}
		after, err := page.edit(before)
		if err != nil {
			return update, nil, err
		}
		if after == nil {
			customized = true
			manual = append(manual, page.path+" is customized: "+page.manual)
		} else if !bytes.Equal(before, after) {
			update.edits = append(update.edits, sourceEdit{path: page.path, before: before, after: after})
			manual = append(manual, "in "+page.path+", "+page.manual)
		}
	}
	if !customized {
		return update, nil, nil
	}
	return scaffoldUpdate{}, manual, nil
}

// upgradeApplicationJS replaces the script an earlier version generated once
// every page that loads it has the map. Any other version keeps working, since
// the map also resolves ./turbo.min.js.
func upgradeApplicationJS(root *os.Root, wired bool) ([]sourceEdit, []string, error) {
	before, err := root.ReadFile(applicationJS)
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if bytes.Contains(before, []byte(`"controllers"`)) {
		return nil, nil, nil
	}
	previous, err := javascriptFiles.ReadFile("javascript/application.v1.js")
	if err != nil {
		return nil, nil, err
	}
	others, err := pagesWithoutMap(root)
	if err != nil {
		return nil, nil, err
	}
	if wired && len(others) == 0 && bytes.Equal(before, previous) {
		after, err := javascriptFiles.ReadFile("javascript/application.js")
		return []sourceEdit{{path: applicationJS, before: before, after: after}}, nil, err
	}
	var notes []string
	for _, name := range others {
		notes = append(notes, name+" loads scripts without the import map: put "+importmapTag+" in its head, in place of any tag for application.js")
	}
	return nil, append(notes, "to use Stimulus controllers, then add this line to "+applicationJS+"\n  import \"controllers\""), nil
}

// pagesWithoutMap lists the other whole pages that load scripts. A bare import
// such as "controllers" fails there.
func pagesWithoutMap(root *os.Root) ([]string, error) {
	var names []string
	err := fs.WalkDir(root.FS(), "web/views", func(name string, entry fs.DirEntry, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil || entry.IsDir() || !strings.HasSuffix(name, ".html.grail") || name == "web/views/layouts/application.html.grail" {
			return err
		}
		src, err := root.ReadFile(name)
		if err != nil {
			return err
		}
		page := htmlComment.ReplaceAll(src, nil)
		whole := strings.HasPrefix(name, "web/views/layouts/") || bytes.Contains(bytes.ToLower(page), []byte("<!doctype"))
		if whole && bytes.Contains(page, []byte("<script")) && !installedTag.Match(page) {
			names = append(names, name)
		}
		return nil
	})
	return names, err
}

var (
	htmlComment  = regexp.MustCompile(`(?s)<!--.*?-->`)
	installedTag = regexp.MustCompile(`\{\{\s*ImportmapTags\(`)
)

// These edits return nil when the source no longer has the generated shape.
func addImportmapTag(src []byte) ([]byte, error) {
	page := htmlComment.ReplaceAll(src, nil)
	if installedTag.Match(page) {
		return src, nil
	}
	if bytes.Count(src, []byte(javascriptTag)) == 1 && bytes.Contains(page, []byte(javascriptTag)) {
		return bytes.Replace(src, []byte(javascriptTag), []byte(importmapTag), 1), nil
	}
	place := []byte(javascriptPlace)
	if !bytes.Contains(src, place) {
		place = []byte(stylesheetTag)
	}
	if bytes.Contains(page, []byte("application.js")) || bytes.Count(src, place) != 1 {
		return nil, nil
	}
	at := bytes.Index(src, place)
	line := src[bytes.LastIndexByte(src[:at], '\n')+1 : at]
	if len(bytes.TrimSpace(line)) != 0 {
		return nil, nil
	}
	return bytes.Replace(src, place, slices.Concat(place, []byte("\n"), line, []byte(importmapTag)), 1), nil
}

func addImportmap(src []byte) ([]byte, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "web/routes.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	policy, found, err := scriptPolicy(file)
	if err != nil {
		return nil, err
	}
	if built, assigned := importmapCalls(file); built {
		served := assigned && bytes.Contains(src, []byte(nestedAssets))
		if served && (!found || allowsAssets(policy) && hasField(policy, "Importmap")) {
			return src, nil
		}
		return nil, nil
	}
	if !found || hasField(policy, "Importmap") || len(policy.Elts) != 0 && !allowsAssets(policy) {
		return nil, nil
	}
	fields := "Importmap: app.Importmap,"
	if len(policy.Elts) == 0 {
		// The comma keeps a policy written over several lines valid.
		fields = `Scripts: []string{"/assets/"}, ` + fields
	}
	at := fset.PositionFor(policy.Lbrace, false).Offset + 1
	return buildImportmap(string(src[:at]) + fields + string(src[at:]))
}

const (
	nestedAssets = `"GET /assets/{name...}"`
	flatAssets   = `"GET /assets/{name}"`
)

// buildImportmap adds the map after the generated asset setup and serves
// nested assets.
func buildImportmap(src string) ([]byte, error) {
	const loaded, assigned = `assets, err := web.LoadAssets(`, "\tapp.Assets = assets\n"
	if strings.Count(src, loaded) != 1 || strings.Count(src, assigned) != 1 || strings.Index(src, loaded) > strings.Index(src, assigned) {
		return nil, nil
	}
	src = strings.Replace(src, assigned, assigned+"\tapp.Importmap, err = web.NewImportmap(assets, pins)\n\tif err != nil {\n\t\treturn nil, err\n\t}\n", 1)
	if !strings.Contains(src, nestedAssets) {
		if strings.Count(src, flatAssets) != 1 {
			return nil, nil
		}
		src = strings.Replace(src, flatAssets, nestedAssets, 1)
	}
	return format.Source([]byte(src))
}

// importmapCalls reports whether the source builds a map and whether it gives
// that map to a controller.
func importmapCalls(file *ast.File) (built, assigned bool) {
	isBuild := func(x ast.Expr) bool {
		call, ok := x.(*ast.CallExpr)
		if !ok {
			return false
		}
		fun, ok := call.Fun.(*ast.SelectorExpr)
		return ok && fun.Sel.Name == "NewImportmap"
	}
	ast.Inspect(file, func(n ast.Node) bool {
		if x, ok := n.(ast.Expr); ok && isBuild(x) {
			built = true
		}
		if set, ok := n.(*ast.AssignStmt); ok {
			field, ok := set.Lhs[0].(*ast.SelectorExpr)
			assigned = assigned || ok && field.Sel.Name == "Importmap" && isBuild(set.Rhs[0])
		}
		return true
	})
	return built, assigned
}

func hasField(lit *ast.CompositeLit, name string) bool {
	return slices.ContainsFunc(lit.Elts, func(element ast.Expr) bool {
		field, ok := element.(*ast.KeyValueExpr)
		if !ok {
			return false
		}
		key, ok := field.Key.(*ast.Ident)
		return ok && key.Name == name
	})
}

// scriptPolicy finds the app's only policy and reports false without one.
func scriptPolicy(file *ast.File) (*ast.CompositeLit, bool, error) {
	name, err := namedImport(file, frameworkWeb)
	if err != nil {
		return nil, false, err
	}
	var policies []*ast.CompositeLit
	ast.Inspect(file, func(n ast.Node) bool {
		if lit, ok := n.(*ast.CompositeLit); ok {
			if kind, ok := lit.Type.(*ast.SelectorExpr); ok && kind.Sel.Name == "ScriptPolicy" {
				if pkg, ok := kind.X.(*ast.Ident); ok && pkg.Name == name {
					policies = append(policies, lit)
				}
			}
		}
		return true
	})
	if name != "web" || len(policies) != 1 {
		return nil, false, nil
	}
	return policies[0], true, nil
}

var stimulusName = regexp.MustCompile(`^[a-z][a-z0-9_]*(/[a-z][a-z0-9_]*)*$`)

// stimulus writes one controller. The import map finds it by its file name.
func (c cli) stimulus(args []string) (result error) {
	if len(args) != 1 {
		return errors.New("usage: grail generate stimulus NAME")
	}
	name := strings.TrimSuffix(strings.ReplaceAll(args[0], "-", "_"), "_controller")
	if !stimulusName.MatchString(name) || strings.Contains(name, "__") {
		return fmt.Errorf("invalid controller name %q: use lowercase words such as line_item or admin/menu", args[0])
	}
	root, err := os.OpenRoot(c.path("."))
	if err != nil {
		return err
	}
	defer closeResource(root, &result)
	if _, err := root.Stat("web/assets/controllers/index.js"); err != nil {
		return errors.New("run grail generate javascript first")
	}
	target := "web/assets/controllers/" + name + "_controller.js"
	if _, err := root.Stat(target); err == nil {
		return fmt.Errorf("%s already exists", target)
	}
	identifier := strings.ReplaceAll(strings.ReplaceAll(name, "/", "--"), "_", "-")
	source := `import {Controller} from "@hotwired/stimulus"

// Connects to data-controller="` + identifier + `"
export default class extends Controller {
  connect() {
  }
}
`
	return writeScaffold(root, "", map[string][]byte{target: []byte(source)}, scaffoldUpdate{})
}

func allowsAssets(policy *ast.CompositeLit) bool {
	for _, element := range policy.Elts {
		field, ok := element.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := field.Key.(*ast.Ident)
		list, isList := field.Value.(*ast.CompositeLit)
		if !ok || !isList || key.Name != "Scripts" {
			continue
		}
		for _, value := range list.Elts {
			if lit, ok := value.(*ast.BasicLit); ok {
				if dir, err := strconv.Unquote(lit.Value); err == nil && dir == "/assets/" {
					return true
				}
			}
		}
	}
	return false
}
