package lint

import (
	"go/ast"
	"go/constant"
	"go/types"
	"reflect"
	"slices"
	"strings"
)

// fieldNames checks names in model.Field[S, V]("name") against the tags of S. A message
// for a name that S doesn't have belongs to no field, so nobody sees it.
func (c *checker) fieldNames() {
	for node := range ast.Preorder(c.file) {
		call, ok := node.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 || !c.info.Types[call.Fun].IsType() {
			continue
		}
		field, ok := types.Unalias(c.info.TypeOf(call.Fun)).(*types.Named)
		if !ok || field.Obj().Name() != "Field" || field.Obj().Pkg() == nil || field.Obj().Pkg().Path() != "github.com/mbriggs/grail/model" {
			continue
		}
		name := c.info.Types[call.Args[0]].Value
		if name == nil || name.Kind() != constant.String || constant.StringVal(name) == "_destroy" { // Remove boxes have no field.
			continue
		}
		if why := fieldProblem(field, constant.StringVal(name)); why != "" && !c.ignored(call.Pos(), "unknown-field") {
			c.report(call.Pos(), "[unknown-field] "+why)
		}
	}
}

func fieldProblem(field *types.Named, name string) string {
	if field.TypeArgs().Len() != 2 { // An editor can ask about half-written code.
		return ""
	}
	owner, value := field.TypeArgs().At(0), field.TypeArgs().At(1)
	fields := map[string][]types.Type{}
	if !tagged(owner, fields, nil) || len(fields) == 0 || types.TypeString(value, nil) == "*mime/multipart.FileHeader" {
		return ""
	}
	short := func(p *types.Package) string { return p.Name() }
	is, found := fields[name]
	if !found {
		return types.TypeString(owner, short) + " has no field tagged \"" + name + "\"" + nearest(name, fields)
	}
	if slices.ContainsFunc(is, func(t types.Type) bool { return fits(t, value) }) {
		return ""
	}
	return "\"" + name + "\" of " + types.TypeString(owner, short) + " is " + types.TypeString(is[0], short) + ", not " + types.TypeString(value, short)
}

// fits allows a pointer to the value, a type of the same kind, such as a Color that is a
// string, and an interface. The text rules take a string for whatever a form sends as text.
func fits(field, value types.Type) bool {
	field, value = field.Underlying(), value.Underlying()
	if ptr, ok := field.(*types.Pointer); ok && !types.Identical(field, value) {
		field = ptr.Elem().Underlying()
	}
	if ptr, ok := value.(*types.Pointer); ok {
		value = ptr.Elem().Underlying()
	}
	_, open := value.(*types.Interface)
	_, plain := field.(*types.Basic)
	return open || types.Identical(field, value) || !plain && types.Identical(value, types.Typ[types.String])
}

// tagged collects the fields of a struct by the names in their tags. It reports false for
// a type that can have others, such as a type parameter. A struct with only json tags has
// none, since JSON also uses the names of fields without a tag.
func tagged(typ types.Type, fields map[string][]types.Type, within []types.Type) bool {
	if ptr, ok := types.Unalias(typ).(*types.Pointer); ok {
		typ = ptr.Elem()
	}
	if _, ok := types.Unalias(typ).(*types.TypeParam); ok {
		return false
	}
	record, ok := typ.Underlying().(*types.Struct)
	if !ok || slices.ContainsFunc(within, func(t types.Type) bool { return types.Identical(t, typ) }) {
		return ok
	}
	for i := range record.NumFields() {
		field, tag := record.Field(i), reflect.StructTag(record.Tag(i))
		names := tagNames(tag, "form", "db")
		if len(names) > 0 {
			names = append(names, tagNames(tag, "json")...)
		}
		for _, name := range names {
			fields[name] = append(fields[name], field.Type())
		}
		// A json tag nests the embedded fields there only, so look inside either way.
		if field.Embedded() && !tagged(field.Type(), fields, append(within, typ)) && len(names) == 0 {
			if _, plain := field.Type().Underlying().(*types.Interface); !plain {
				return false
			}
		}
	}
	return true
}

// nearest suggests a name that differs by a slip or two.
func nearest(name string, fields map[string][]types.Type) string {
	best, least := "", 3
	for other := range fields {
		if d := distance(name, other); d < least || d == least && other < best {
			best, least = other, d
		}
	}
	if best == "" {
		return ""
	}
	return ". Did you mean \"" + best + "\"?"
}

// distance counts the letters to add, drop or change.
func distance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		before := row[0]
		row[0]++
		for j := range len(b) {
			cost := before
			if a[i] != b[j] {
				cost++
			}
			before = row[j+1]
			row[j+1] = min(cost, before+1, row[j]+1)
		}
	}
	return row[len(b)]
}

func tagNames(tag reflect.StructTag, keys ...string) (names []string) {
	for _, key := range keys {
		if name, _, _ := strings.Cut(tag.Get(key), ","); name != "" && name != "-" {
			names = append(names, name)
		}
	}
	return names
}
