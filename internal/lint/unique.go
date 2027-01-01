package lint

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// uniqueMessages finds form fields saved to a column with a unique index whose conflict
// nobody turns into a message. A visitor who picks a taken value then gets a 500.
func (c *checker) uniqueMessages() {
	for node := range ast.Preorder(c.file) {
		assign, ok := node.(*ast.AssignStmt)
		if !ok || len(assign.Lhs) != len(assign.Rhs) {
			continue
		}
		for i, left := range assign.Lhs {
			to, ok := ast.Unparen(left).(*ast.SelectorExpr)
			if ok {
				c.uniqueField(to, assign.Rhs[i])
			}
		}
	}
}

func (c *checker) uniqueField(to *ast.SelectorExpr, value ast.Expr) {
	field, tag := c.structField(to)
	column := tag.Get("db")
	row := named(c.info.TypeOf(to.X))
	if field == nil || column == "" || row == nil || !c.fromForm(value, column, field.Name()) || !c.saves(row) {
		return
	}
	index := c.uniqueIndex(row, column)
	if index == "" || c.conflictChecked(row, field.Name(), index) || c.ignored(to.Pos(), "unique-message") {
		return
	}
	table := tableName(row)
	if !c.local(row) {
		table = row.Obj().Pkg().Name() + "." + table
	}
	c.report(to.Pos(), fmt.Sprintf("[unique-message] two rows can't have the same %[1]s, and a visitor who repeats one gets a 500. Save in record.Transaction, and when %[2]s.IsUniqueConflict(err, %[2]s.%[3]s), return an error for that field", column, table, field.Name()))
}

func (c *checker) local(row *types.Named) bool {
	return slices.ContainsFunc(c.pkg, func(f *ast.File) bool {
		return slices.ContainsFunc(f.Decls, func(d ast.Decl) bool { return d.Pos() <= row.Obj().Pos() && row.Obj().Pos() < d.End() })
	})
}

func named(typ types.Type) *types.Named {
	if typ == nil {
		return nil
	}
	if ptr, ok := types.Unalias(typ).(*types.Pointer); ok {
		typ = ptr.Elem()
	}
	is, _ := types.Unalias(typ).(*types.Named)
	if is == nil || is.Obj().Pkg() == nil {
		return nil
	}
	return is
}

func (c *checker) structField(sel *ast.SelectorExpr) (*types.Var, reflect.StructTag) {
	owner := named(c.info.TypeOf(sel.X))
	if owner == nil {
		return nil, ""
	}
	if record, ok := owner.Underlying().(*types.Struct); ok {
		for i := range record.NumFields() {
			if record.Field(i).Name() == sel.Sel.Name {
				return record.Field(i), reflect.StructTag(record.Tag(i))
			}
		}
	}
	return nil, ""
}

// fromForm reports whether a value comes from the form field of the same name. One made from
// another field, such as a slug from a title, has no field to put a message on.
func (c *checker) fromForm(value ast.Expr, column, name string) bool {
	for node := range ast.Preorder(value) {
		if sel, ok := node.(*ast.SelectorExpr); ok {
			if _, tag := c.structField(sel); tag.Get("form") != "" && (tag.Get("form") == column || sel.Sel.Name == name) {
				return true
			}
		}
	}
	return false
}

// saves reports whether this package saves rows of the type.
func (c *checker) saves(row *types.Named) bool {
	return c.calling("Save", func(call *ast.CallExpr) bool {
		if len(call.Args) != 3 {
			return false
		}
		// A Save of the application's own may check for the conflict itself.
		return c.isTable(selector(call.Fun).X, row)
	})
}

func (c *checker) isTable(x ast.Expr, row *types.Named) bool {
	table := named(c.info.TypeOf(x))
	return table != nil && table.Obj().Pkg() == row.Obj().Pkg() && table.Obj().Name() == "table"+row.Obj().Name()
}

func (c *checker) calling(name string, matches func(*ast.CallExpr) bool) bool {
	for _, file := range c.pkg {
		for node := range ast.Preorder(file) {
			if call, ok := node.(*ast.CallExpr); ok {
				if sel := selector(call.Fun); sel != nil && sel.Sel.Name == name && matches(call) {
					return true
				}
			}
		}
	}
	return false
}

// conflictChecked accepts IsUniqueConflict for the column, or for a variable that may hold it, and the index's name in any
// string, or a constant, as with pg.Constraint.
func (c *checker) conflictChecked(row *types.Named, field, index string) bool {
	if c.calling("IsUniqueConflict", func(call *ast.CallExpr) bool {
		if len(call.Args) != 2 {
			return false
		}
		on := selector(call.Fun).X
		if sel, ok := ast.Unparen(call.Args[1]).(*ast.SelectorExpr); ok {
			if sel.Sel.Name != field && sel.Sel.Name != field+"Column" {
				return false
			}
			on = sel.X
		}
		return c.isTable(on, row)
	}) {
		return true
	}
	return slices.ContainsFunc(c.pkg, func(file *ast.File) bool {
		if ast.IsGenerated(file) { // The record's own file names every index.
			return false
		}
		for node := range ast.Preorder(file) {
			if expr, ok := node.(ast.Expr); ok {
				if value := c.info.Types[expr].Value; value != nil && value.Kind() == constant.String && constant.StringVal(value) == index {
					return true
				}
			}
		}
		return false
	})
}

// tableName finds the query variable of a record, such as Products for a Product.
func tableName(row *types.Named) string {
	scope := row.Obj().Pkg().Scope()
	for _, name := range scope.Names() {
		if v, ok := scope.Lookup(name).(*types.Var); ok {
			if table := named(v.Type()); table != nil && table.Obj().Name() == "table"+row.Obj().Name() {
				return name
			}
		}
	}
	return row.Obj().Name()
}

// uniqueIndex reads the name of an index on just this column from the generated file that
// declares the record. Types alone don't carry it. An index on some rows or on an
// expression is left out, because a repeated value may be fine there.
func (c *checker) uniqueIndex(row *types.Named, column string) string {
	path := c.files.PositionFor(row.Obj().Pos(), false).Filename
	if !strings.HasSuffix(path, ".gen.go") {
		return ""
	}
	// #nosec G304 -- The type checker has just read this file.
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	file, err := parser.ParseFile(token.NewFileSet(), path, data, parser.SkipObjectResolution)
	if err != nil {
		return ""
	}
	for node := range ast.Preorder(file) {
		lit, ok := node.(*ast.CompositeLit)
		if !ok || !definitionOf(lit.Type, row.Obj().Name()) {
			continue
		}
		indexes, _ := member(lit, "Indexes").(*ast.CompositeLit)
		if indexes == nil {
			return ""
		}
		for _, each := range indexes.Elts {
			if index, ok := each.(*ast.CompositeLit); ok && onlyColumn(index, column) {
				return text(member(index, "Name"))
			}
		}
	}
	return ""
}

func definitionOf(typ ast.Expr, row string) bool {
	index, ok := typ.(*ast.IndexExpr)
	if !ok {
		return false
	}
	of, ok := index.Index.(*ast.Ident)
	sel := selector(index.X)
	return ok && of.Name == row && sel != nil && sel.Sel.Name == "Definition"
}

func onlyColumn(index *ast.CompositeLit, column string) bool {
	columns, ok := member(index, "Columns").(*ast.CompositeLit)
	if !ok || len(columns.Elts) != 1 || text(columns.Elts[0]) != column {
		return false
	}
	target := text(member(index, "TargetSQL"))
	if target == "" { // A constraint covers the whole column.
		return true
	}
	// PostgreSQL quotes a name only when it has to.
	term, ok := strings.CutPrefix(strings.Replace(target, strconv.Quote(column), column, 1), "("+column)
	return ok && (strings.HasPrefix(term, " ") || strings.HasPrefix(term, ")")) && !strings.Contains(term, ") WHERE ")
}

func member(lit *ast.CompositeLit, name string) ast.Expr {
	for _, each := range lit.Elts {
		if pair, ok := each.(*ast.KeyValueExpr); ok {
			if key, ok := pair.Key.(*ast.Ident); ok && key.Name == name {
				return pair.Value
			}
		}
	}
	return nil
}

func text(value ast.Expr) string {
	lit, ok := value.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return ""
	}
	s, _ := strconv.Unquote(lit.Value)
	return s
}
