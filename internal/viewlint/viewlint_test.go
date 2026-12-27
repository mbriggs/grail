package viewlint_test

import (
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/lint"
	"github.com/mbriggs/grail/internal/view"
	"github.com/mbriggs/grail/internal/viewlint"
	"github.com/mbriggs/grail/internal/viewlint/testdata/shop"
	"golang.org/x/tools/go/packages"
)

// Lint has to refuse what startup refuses, and nothing else.
func TestCheckAgreesWithStartup(t *testing.T) {
	t.Parallel()
	loaded, err := packages.Load(&packages.Config{Mode: packages.LoadSyntax}, "./testdata/shop")
	if err != nil || len(loaded) != 1 || len(loaded[0].Errors) > 0 {
		t.Fatal(loaded, err)
	}
	pkg := loaded[0]
	var got []string
	for _, file := range pkg.Syntax {
		name := pkg.Fset.Position(file.Pos()).Filename
		viewlint.Check(lint.Source{File: file, Files: pkg.Fset, Info: pkg.TypesInfo, Filename: name, Path: "shop/" + filepath.Base(name)}, func(d lint.Diagnostic) {
			got = append(got, d.Message)
		})
	}
	files, err := fs.Sub(shop.Files, "views")
	if err != nil {
		t.Fatal(err)
	}
	for name, binding := range shop.Views {
		_, startup := view.Load(files, binding)
		if refused := startup != nil; refused != strings.HasPrefix(name, "bad") {
			t.Errorf("%s: startup says %v", name, startup)
		}
		where := "shop/views/items/" + name + ".html.grail:"
		if name == "bad_partial" { // The mistake is in the partial.
			where = "shop/views/items/_slug.html.grail:"
		}
		if found := slices.ContainsFunc(got, func(m string) bool { return strings.HasPrefix(m, "[view-comparison] "+where) }); found != (startup != nil) {
			t.Errorf("%s: startup says %v, lint says %q", name, startup, got)
		}
	}
	if len(got) != len(shop.Views)-1 {
		t.Errorf("want one message for each bad view, got %q", got)
	}
	if want := `[view-comparison] shop/views/items/bad_text.html.grail:1:1: can't compare *string with "". The app won't start. Compare them in Go`; !slices.Contains(got, want) {
		t.Errorf("got %q", got)
	}
}
