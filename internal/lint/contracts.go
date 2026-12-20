package lint

import (
	"go/ast"
	"go/token"
	"go/types"
	"reflect"
	"strings"

	"github.com/mbriggs/grail/internal/formvalue"
)

func outbound(pkg, name string) bool {
	switch pkg {
	case "net/http":
		switch name {
		case "Do", "Get", "Head", "Post", "PostForm", "RoundTrip":
			return true
		}
	case "net/smtp":
		return name == "SendMail" || name == "Dial"
	case "github.com/mbriggs/grail/webpush":
		return name == "Send"
	case "github.com/mbriggs/grail/cache":
		return strings.HasPrefix(name, "Fetch")
	}
	return false
}

func (c *checker) recordForm(sel *ast.SelectorExpr) {
	if sel.Sel.Name != "RecordForm" && sel.Sel.Name != "ChildRecordForm" {
		return
	}
	if owner(c.info, sel.Sel) != "github.com/mbriggs/grail/web" {
		return
	}
	args := c.info.Instances[sel.Sel].TypeArgs
	if args.Len() < 2 {
		return
	}
	row, _ := args.At(0).Underlying().(*types.Struct)
	input, _ := args.At(1).Underlying().(*types.Struct)
	if row == nil || input == nil {
		return
	}
	if problem := formProblem(row, input, sel.Sel.Name == "ChildRecordForm"); problem != "" {
		c.report(sel.Pos(), "[record-form-tags] "+problem)
	}
}

func formProblem(row, input *types.Struct, child bool) string {
	fields := recordFields(row)
	if child && !childID(fields["id"]) {
		return "child record needs an integer ID tagged db:\"id\""
	}
	seen := map[string]bool{}
	for i := range input.NumFields() {
		tag := reflect.StructTag(input.Tag(i))
		name, ok := tag.Lookup("form")
		if !ok || name == "-" {
			continue
		}
		if seen[name] || !formvalue.ValidName(name) || tag.Get("label") == "" || child && (name == "id" || name == "_destroy") {
			return "invalid or duplicate form field " + name
		}
		seen[name] = true
		dst, src := input.Field(i), fields[name]
		if !matchingField(src, dst) {
			return "record field mismatch for " + name
		}
	}
	if len(seen) == 0 {
		return "no record fields"
	}
	return ""
}

func matchingField(src, dst *types.Var) bool {
	return src != nil && dst.Exported() && !dst.Embedded() && dst.Name() == src.Name() && types.Identical(dst.Type(), src.Type())
}

func childID(field *types.Var) bool {
	if field == nil || field.Name() != "ID" {
		return false
	}
	typ, ok := field.Type().Underlying().(*types.Basic)
	return ok && typ.Kind() >= types.Int && typ.Kind() <= types.Int64
}

func (c *checker) validation() {
	ast.PreorderStack(c.file, nil, func(n ast.Node, stack []ast.Node) bool {
		ret, ok := n.(*ast.ReturnStmt)
		if !ok || len(ret.Results) != 1 {
			return true
		}
		lit, ok := ret.Results[0].(*ast.CompositeLit)
		if !ok || len(lit.Elts) != 0 {
			return true
		}
		named, ok := c.info.TypeOf(lit).(*types.Named)
		if !ok || named.Obj().Name() != "Errors" || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != "github.com/mbriggs/grail/model" {
			return true
		}
		if returnsError(c.info, stack) {
			c.emit(Diagnostic{Pos: lit.Pos(), NilEnd: lit.End(), Message: "[zero-validation-error] empty validation errors become a non-nil error"})
		}
		return true
	})
}

func returnsError(info *types.Info, stack []ast.Node) bool {
	for i := len(stack) - 1; i >= 0; i-- {
		var typ types.Type
		switch fn := stack[i].(type) {
		case *ast.FuncDecl:
			typ = info.TypeOf(fn.Name)
		case *ast.FuncLit:
			typ = info.TypeOf(fn)
		default:
			continue
		}
		sig, ok := typ.(*types.Signature)
		return ok && sig.Results().Len() == 1 && types.Identical(sig.Results().At(0).Type(), types.Universe.Lookup("error").Type())
	}
	return false
}

// On Windows Clean returns native separators even for a slash-separated
// relative path. Compare values expressed in the same path convention.
func (c *checker) pathComparisons() {
	for node := range ast.Preorder(c.file) {
		cmp, ok := node.(*ast.BinaryExpr)
		if !ok || cmp.Op != token.NEQ && cmp.Op != token.EQL {
			continue
		}
		c.cleanComparison(cmp.X, cmp.Y)
		c.cleanComparison(cmp.Y, cmp.X)
	}
}

func (c *checker) cleanComparison(x, y ast.Expr) {
	call, ok := ast.Unparen(x).(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return
	}
	sel := selector(call.Fun)
	if sel != nil && sel.Sel.Name == "Clean" && owner(c.info, sel.Sel) == "path/filepath" && c.sameHandle(call.Args[0], y) {
		c.report(call.Pos(), "[path-separators] compare with filepath.FromSlash on the original path")
	}
}

func recordFields(row *types.Struct) map[string]*types.Var {
	fields := map[string]*types.Var{}
	for i := range row.NumFields() {
		name := reflect.StructTag(row.Tag(i)).Get("db")
		if _, duplicate := fields[name]; duplicate {
			fields[name] = nil
			continue
		}
		fields[name] = row.Field(i)
	}
	return fields
}
