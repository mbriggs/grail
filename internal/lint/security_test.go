package lint

import (
	"go/ast"
	"go/types"
	"testing"
)

func TestSecurityPackageClassifiers(t *testing.T) {
	for _, path := range []string{
		"github.com/mbriggs/grail/richtext",
		"github.com/mbriggs/grail/web",
		"github.com/mbriggs/grail/internal/view",
	} {
		if !frameworkHTMLPackage(path) {
			t.Errorf("frameworkHTMLPackage(%q) = false, want true", path)
		}
	}
	if frameworkHTMLPackage("github.com/mbriggs/grail/examples/campfire/chat") {
		t.Error("example package should not be classified as framework HTML")
	}

	for _, path := range []string{
		"github.com/mbriggs/grail/job",
		"github.com/mbriggs/grail/job/sqlite",
		"github.com/mbriggs/grail/record/sqlite",
		"github.com/mbriggs/grail/testdb/pg",
		"github.com/mbriggs/grail/cmd/grail",
	} {
		if !frameworkSQLPackage(path) {
			t.Errorf("frameworkSQLPackage(%q) = false, want true", path)
		}
	}
	for _, path := range []string{
		"example.com/app",
		"github.com/mbriggs/grail/examples/campfire/chat",
	} {
		if frameworkSQLPackage(path) {
			t.Errorf("frameworkSQLPackage(%q) = true, want false", path)
		}
	}
}

func TestSecurityHelperEdgeCases(t *testing.T) {
	if isHTTPRequest(nil) {
		t.Error("isHTTPRequest(nil) = true, want false")
	}
	if enclosingFuncBody(nil) != nil {
		t.Error("enclosingFuncBody(nil) != nil")
	}
	c := checker{
		file: &ast.File{},
		info: &types.Info{Defs: map[*ast.Ident]types.Object{}, Types: map[ast.Expr]types.TypeAndValue{}},
	}
	if got := c.pkgPath(); got != "" {
		t.Errorf("empty file pkgPath = %q, want empty", got)
	}
	if c.unboundedLimitValue(&ast.Ident{Name: "x"}) {
		t.Error("unboundedLimitValue on non-constant = true, want false")
	}
}
