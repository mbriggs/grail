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
	fields := recordFields(row, input)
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
			return fieldMismatch(name, src, dst)
		}
	}
	if len(seen) == 0 {
		return "no record fields"
	}
	return ""
}

// ownFields finds the fields of a struct that is its own record. Those need no db tag.
func ownFields(row *types.Struct, fields map[string]*types.Var) {
	for i := range row.NumFields() {
		tag := reflect.StructTag(row.Tag(i))
		if tag.Get("db") != "" {
			continue
		}
		if name := tag.Get("form"); name != "" && name != "-" {
			fields[name] = row.Field(i)
		} else if row.Field(i).Name() == "ID" {
			fields["id"] = row.Field(i)
		}
	}
}

// Keep this wording in step with web.RecordForm, which panics at startup.
func fieldMismatch(name string, src, dst *types.Var) string {
	problem := "record field mismatch for " + name + ": "
	if src == nil {
		return problem + "the record needs exactly one exported field tagged db:\"" + name + "\""
	}
	return problem + "the input has " + fieldType(dst) + " but the record has " + fieldType(src)
}

func fieldType(field *types.Var) string {
	return field.Name() + " " + types.TypeString(field.Type(), func(p *types.Package) string { return p.Name() })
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
		if !ok {
			return true
		}
		for i, expr := range ret.Results {
			value := types.Unalias(c.info.TypeOf(expr))
			if ptr, ok := value.(*types.Pointer); ok {
				value = types.Unalias(ptr.Elem())
			}
			typ, ok := value.(*types.Named)
			if !ok || typ.Obj().Name() != "Errors" || typ.Obj().Pkg() == nil || typ.Obj().Pkg().Path() != "github.com/mbriggs/grail/model" {
				continue
			}
			if returnsError(c.info, stack, i) && !c.knownIssues(expr, ret, stack) {
				c.validationResult(ast.Unparen(expr))
			}
		}
		return true
	})
}

// Recognize direct evidence in the return block without assuming a
// conditional Add in another branch ran.
func (c *checker) knownIssues(expr ast.Expr, ret *ast.ReturnStmt, stack []ast.Node) bool {
	var list []ast.Stmt
	known := false
	switch block := stack[len(stack)-1].(type) {
	case *ast.BlockStmt:
		list = block.List
		guard, ok := stack[len(stack)-2].(*ast.IfStmt)
		known = ok && guard.Body == block && c.nonempty(guard.Cond, expr)
	case *ast.CaseClause:
		list = block.Body
	case *ast.CommClause:
		list = block.Body
	}
	for _, stmt := range list {
		if stmt == ret {
			return known
		}
		if assign, ok := stmt.(*ast.AssignStmt); ok {
			for _, lhs := range assign.Lhs {
				if c.sameHandle(lhs, expr) {
					known = false
				}
			}
		} else if c.addedIssue(stmt, expr) {
			known = true
		}
	}
	return false
}

func (c *checker) addedIssue(stmt ast.Stmt, expr ast.Expr) bool {
	st, ok := stmt.(*ast.ExprStmt)
	if !ok {
		return false
	}
	call, ok := st.X.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel := selector(call.Fun)
	return sel != nil && c.sameHandle(sel.X, expr) && (sel.Sel.Name == "AddBase" || sel.Sel.Name == "AddCode" || sel.Sel.Name == "Add")
}
func (c *checker) nonempty(cond, expr ast.Expr) bool {
	cmp, ok := cond.(*ast.BinaryExpr)
	if !ok || cmp.Op != token.NEQ && cmp.Op != token.GTR {
		return false
	}
	n, ok := cmp.Y.(*ast.BasicLit)
	if !ok || n.Value != "0" {
		return false
	}
	call, ok := cmp.X.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel := selector(call.Fun)
	return sel != nil && sel.Sel.Name == "Len" && c.sameHandle(sel.X, expr)
}

func (c *checker) validationResult(expr ast.Expr) {
	d := Diagnostic{Pos: expr.Pos(), Message: "[zero-validation-error] return validation errors with .Err() so success returns nil"}
	if lit, ok := expr.(*ast.CompositeLit); ok && len(lit.Elts) == 0 {
		d.NilEnd = lit.End()
	}
	c.emit(d)
}

func returnsError(info *types.Info, stack []ast.Node, index int) bool {
	for i := len(stack) - 1; i >= 0; i-- {
		var typ types.Type
		switch fn := stack[i].(type) {
		case *ast.FuncDecl:
			if fn.Recv != nil && fn.Name.Name == "Err" && owner(info, fn.Name) == "github.com/mbriggs/grail/model" {
				return false
			}
			typ = info.TypeOf(fn.Name)
		case *ast.FuncLit:
			typ = info.TypeOf(fn)
		default:
			continue
		}
		sig, ok := typ.(*types.Signature)
		return ok && sig.Results().Len() > index && types.Identical(sig.Results().At(index).Type(), types.Universe.Lookup("error").Type())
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

func recordFields(row, input *types.Struct) map[string]*types.Var {
	fields := map[string]*types.Var{}
	for i := range row.NumFields() {
		name := reflect.StructTag(row.Tag(i)).Get("db")
		if _, duplicate := fields[name]; duplicate {
			fields[name] = nil
			continue
		}
		fields[name] = row.Field(i)
	}
	if types.Identical(row, input) {
		ownFields(row, fields)
	}
	return fields
}
