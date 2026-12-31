package view

import (
	"encoding"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	helpers "github.com/mbriggs/grail/helper"
	"github.com/mbriggs/grail/internal/naming"
)

// builder turns the evaluated dynamic arguments of one call into the values
// its method expects. Constants and options were checked and converted once. It
// fails when an argument that needs a value is nil.
type builder func([]any) ([]reflect.Value, error)

type operand func([]any) reflect.Value

func (s scope) call(n *ast.CallExpr) value {
	m, r := s.resolve(n, false)
	if takesBlock(m) && len(n.Args) < m.Type.NumIn()-1 {
		s.missingBlock(n)
	}
	if m.Type.NumOut() != 1 && !(m.Type.NumOut() == 2 && m.Type.Out(1) == errorType) {
		reject("invalid result from %s", m.Name)
	}
	if s.plain && m.Type.Out(0) == htmlType {
		reject("%s returns HTML, which a text template cannot use", m.Name)
	}
	result := m.Type.Out(0)
	build, args := s.arguments(n, m, m.Type.NumIn())
	if build == nil {
		return value{code: "(" + strings.Join(append([]string{r.code + "." + m.Name}, args...), " ") + ")", typ: result}
	}
	run := func(receiver any, args ...any) (any, error) {
		in, err := build(args)
		if err != nil {
			return nil, err
		}
		out := m.Func.Call(append([]reflect.Value{reflect.ValueOf(receiver)}, in...))
		if len(out) == 2 && !out[1].IsNil() {
			return nil, out[1].Interface().(error)
		}
		return out[0].Interface(), nil
	}
	// Grail's own helpers are pure, so a call without page data fails now or never.
	if r.typ == baseHelpers && len(args) == 0 {
		if _, err := run(helpers.Base{}); err != nil {
			reject("%v", err)
		}
	}
	id := "call" + strconv.Itoa(len(s.funcs))
	s.funcs[id] = run
	return value{code: "(" + strings.Join(append([]string{id, r.code}, args...), " ") + ")", typ: result}
}

// resolve finds a method on an explicit value or, for a bare name, a helper.
// Go cannot overload LinkTo for a label and a block. A helper's block form is
// the method named with a Block suffix.
func (s scope) resolve(call *ast.CallExpr, block bool) (reflect.Method, value) {
	if call.Ellipsis.IsValid() {
		reject("expected method call")
	}
	if id, ok := call.Fun.(*ast.Ident); ok {
		if m, r, ok := s.helper(id.Name, block); ok {
			return m, r
		}
		if m, _, ok := s.helper(id.Name, true); ok && takesBlock(m) {
			s.missingBlock(call)
		}
		reject("unknown helper %s", id.Name)
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		reject("expected method call")
	}
	r := s.expr(sel.X)
	if field, found := slotField(r.typ, sel.Sel.Name); found {
		return s.slot(r, field, block)
	}
	m, ok := findMethod(r.typ, sel.Sel.Name, block)
	if !ok {
		if b, found := findMethod(r.typ, sel.Sel.Name, true); found && takesBlock(b) {
			s.missingBlock(call)
		}
		if slots := slotNames(r.typ); len(slots) > 0 {
			reject("%v has no slot or method %s. Its slots are %s", r.typ, sel.Sel.Name, strings.Join(slots, ", "))
		}
		reject("unsupported method %v.%s", r.typ, sel.Sel.Name)
	}
	return m, r
}

func findMethod(t reflect.Type, name string, block bool) (reflect.Method, bool) {
	if t.Kind() == reflect.Interface {
		return reflect.Method{}, false
	}
	if block {
		if m, ok := t.MethodByName(name + "Block"); ok {
			return m, true
		}
	}
	return t.MethodByName(name)
}

var baseHelpers = reflect.TypeFor[helpers.Base]()

// Application helpers come from the receiver's Helpers method. A standalone
// render uses its own receiver. Both can fall back to the stateless helpers, then
// to a method the application added to the receiver.
func (s scope) helper(name string, block bool) (reflect.Method, value, bool) {
	if !token.IsExported(name) {
		reject("unknown function %s", name)
	}
	var sources []value
	view, hasView := s.names["view"]
	if hasView {
		provider, found := view.typ.MethodByName("Helpers")
		if found && view.typ.Kind() != reflect.Interface && provider.Type.NumIn() == 1 && provider.Type.NumOut() == 1 && provider.Type.Out(0).Kind() == reflect.Struct {
			sources = append(sources, value{code: "(" + view.code + ".Helpers)", typ: provider.Type.Out(0)})
		} else if isHelper(view.typ) {
			sources = append(sources, view)
		}
	}
	s.funcs["helpers"] = func() helpers.Base { return helpers.Base{} }
	sources = append(sources, value{code: "(helpers)", typ: baseHelpers})
	if hasView {
		sources = append(sources, view)
	}
	fn, owner, isListed := listedFunc(sources, name, block)
	for _, source := range sources {
		if m, ok := findMethod(source.typ, name, block); ok {
			if isListed {
				reject("%s is in Funcs, but %v already has a helper with that name", name, source.typ)
			}
			return m, source, true
		}
	}
	return fn, owner, isListed
}

func takesBlock(m reflect.Method) bool {
	in := m.Type.NumIn()
	return in > 1 && returnsHTML(m.Type) && blockSignature(m.Type.In(in-1))
}

func (s scope) missingBlock(call *ast.CallExpr) {
	if !s.plain { // A text template can't use the block either.
		name := printGo(call.Fun)
		reject("%s takes a block. Write {%% %s(...) do %%} and {%% end %%}", name, name)
	}
}

// listedFunc finds a plain function in the Funcs of an application's helper.
func listedFunc(sources []value, name string, block bool) (reflect.Method, value, bool) {
	for _, source := range sources {
		helper, ok := reflect.Zero(source.typ).Interface().(interface{ Funcs() helpers.Funcs })
		if !ok || source.typ.Kind() != reflect.Struct {
			continue
		}
		funcs := helper.Funcs()
		if fn := funcs[name+"Block"]; block && fn != nil {
			return asMethod(source.typ, name+"Block", fn), source, true
		}
		if fn, ok := funcs[name]; ok {
			return asMethod(source.typ, name, fn), source, true
		}
	}
	return reflect.Method{}, value{}, false
}

// listed marks a method that the template engine can't find by itself.
const listed = -1

// asMethod gives a function the receiver that every helper has, and ignores it.
func asMethod(receiver reflect.Type, name string, fn any) reflect.Method {
	f := reflect.ValueOf(fn)
	if f.Kind() != reflect.Func || f.IsNil() {
		reject("%s in Funcs isn't a function", name)
	}
	in := []reflect.Type{receiver}
	for i := range f.Type().NumIn() {
		in = append(in, f.Type().In(i))
	}
	var out []reflect.Type
	for i := range f.Type().NumOut() {
		out = append(out, f.Type().Out(i))
	}
	typ := reflect.FuncOf(in, out, f.Type().IsVariadic())
	call := f.Call
	if typ.IsVariadic() {
		call = f.CallSlice // The last value already holds the rest.
	}
	return reflect.Method{Name: name, Type: typ, Index: listed, Func: reflect.MakeFunc(typ, func(args []reflect.Value) []reflect.Value { return call(args[1:]) })}
}

// isHelper recognizes a standalone receiver that supplies its own helpers.
func isHelper(t reflect.Type) bool {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return false
	}
	return t.Size() == 0 || slices.ContainsFunc(reflect.VisibleFields(t), func(f reflect.StructField) bool {
		return f.Anonymous && f.Type == baseHelpers
	})
}

// signature holds what a method accepts from a template.
type signature struct {
	rest, optional reflect.Type
	params         []reflect.Type
}

func signatureOf(m reflect.Method, end int, given []ast.Expr, options *ast.CompositeLit) signature {
	params := make([]reflect.Type, 0, end)
	for i := 1; i < end; i++ {
		params = append(params, m.Type.In(i))
	}
	sig := signature{params: params}
	if last := len(params) - 1; last >= 0 {
		want := params[last]
		if m.Type.IsVariadic() {
			want = want.Elem()
		}
		switch {
		case isOptions(want) && options == nil && len(given) == len(params) && !isWritten(given[last]):
			params[last] = want // A value built in Go fills the options as a whole.
		case isOptions(want):
			sig.params, sig.optional = params[:last], want
		case m.Type.IsVariadic():
			sig.params, sig.rest = params[:last], want
		}
	}
	if options != nil && sig.optional == nil {
		reject("%s takes no named options", m.Name)
	}
	if n := len(sig.params); len(given) < n || len(given) > n && sig.rest == nil {
		reject("wrong argument count for %s", m.Name)
	}
	return sig
}

func (g signature) want(i int) reflect.Type {
	if i < len(g.params) {
		return g.params[i]
	}
	return g.rest
}

// arguments checks a call against parameters 1 to end of the method. A nil
// builder means the template engine can pass every argument as written.
func (s scope) arguments(call *ast.CallExpr, m reflect.Method, end int) (builder, []string) {
	given, options := callOptions(call)
	sig := signatureOf(m, end, given, options)
	var dynamic []string
	var operands []operand
	var written []string
	needed := map[int]string{}
	simple := m.Index != listed && !m.Type.IsVariadic() && sig.optional == nil && end == m.Type.NumIn()
	for i, x := range given {
		want := sig.want(i)
		simple = simple && engineArgument(x, want)
		before := len(dynamic)
		what := fmt.Sprintf("%s argument %d", m.Name, i+1)
		get, renamed := s.operand(x, want, &dynamic, what)
		if renamed && want.Kind() != reflect.String {
			needed[before] = what
		}
		operands = append(operands, get)
		simple = simple && !renamed
		if len(dynamic) > before {
			written = append(written, dynamic[before])
		} else if simple {
			written = append(written, strconv.Quote(constant.StringVal(literal(ast.Unparen(x)))))
		}
	}
	if simple {
		return nil, written
	}
	if options != nil || sig.optional != nil && !m.Type.IsVariadic() {
		operands = append(operands, s.options(options, sig.optional, &dynamic, m.Name))
	}
	return func(args []any) ([]reflect.Value, error) {
		for i, what := range needed {
			if v := reflect.ValueOf(args[i]); v.Kind() == reflect.Pointer && v.IsNil() {
				return nil, fmt.Errorf("%s is nil. Check it first, as in {%% if value != nil %%}", what)
			}
		}
		in := make([]reflect.Value, len(operands))
		for i, get := range operands {
			in[i] = get(args)
		}
		return in, nil
	}, dynamic
}

// isNamedText reports a text type such as web.Paths that must become a string
// first. Trusted markup is not text. Passing it as a string would show its tags.
func isNamedText(want, got reflect.Type) bool {
	return want == reflect.TypeFor[string]() && got != want && got.Kind() == reflect.String && got.PkgPath() != "html/template"
}

// converts reports a value that becomes the wanted type without losing anything.
func converts(want, got reflect.Type) bool {
	return isNamedText(want, got) || widens(want, got) || pointsTo(want, got)
}

// pointsTo reports a pointer to the wanted type, such as a nullable column or a
// record that may be missing.
func pointsTo(want, got reflect.Type) bool {
	if got.Kind() != reflect.Pointer || want.Kind() == reflect.Pointer || want.Kind() == reflect.Interface {
		return false
	}
	return got.Elem() == want || isNamedText(want, got.Elem()) || widens(want, got.Elem())
}

// widens reports a smaller integer, such as a 32-bit ID given to a path. A named type
// can mean something else, such as cents.
func widens(want, got reflect.Type) bool {
	signed := func(t reflect.Type) bool {
		return t.PkgPath() == "" && t.Kind() >= reflect.Int && t.Kind() <= reflect.Int64
	}
	return signed(want) && signed(got) && got != want && want.Kind() != reflect.Int && (want.Kind() == reflect.Int64 || got.Kind() != reflect.Int && got.Bits() < want.Bits())
}

// The engine converts nothing but string literals the way this compiler does.
func engineArgument(x ast.Expr, want reflect.Type) bool {
	switch n := ast.Unparen(x).(type) {
	case *ast.BasicLit:
		return n.Kind == token.STRING && want.Kind() == reflect.String
	case *ast.UnaryExpr, *ast.CompositeLit:
		return false
	case *ast.Ident:
		return n.Name != "true" && n.Name != "false" && n.Name != "nil" && want.Kind() != reflect.Pointer
	}
	return want.Kind() != reflect.Pointer
}

func isOptions(t reflect.Type) bool {
	return t == reflect.TypeFor[helpers.Attrs]() || t.Kind() == reflect.Struct && strings.HasSuffix(t.Name(), "Options")
}

// isWritten reports a literal or group. Only a Go value can be a whole options
// struct, so one of these in its place is an argument too many.
func isWritten(x ast.Expr) bool {
	x = ast.Unparen(x)
	kind, _ := literalNode(x)
	return kind != "" || literal(x) != nil
}

// options resolves each name to a field, including promoted fields.
func (s scope) options(lit *ast.CompositeLit, t reflect.Type, dynamic *[]string, method string) operand {
	base := reflect.New(t).Elem()
	type setter struct {
		get   operand
		index []int
	}
	var setters []setter
	if lit != nil {
		pairs(lit, func(key string, x ast.Expr) {
			field, ok := optionField(t, key)
			if !ok {
				reject("%s has no option %q", method, key)
			}
			if _, err := base.FieldByIndexErr(field.Index); err != nil {
				reject("%s option %q: embed the options by value, not as a pointer", method, key)
			}
			checkNames(key, x)
			before := len(*dynamic)
			get, _ := s.operand(x, field.Type, dynamic, fmt.Sprintf("%s option %q", method, key))
			if len(*dynamic) == before && !shared(field.Type) {
				base.FieldByIndex(field.Index).Set(get(nil))
				return
			}
			setters = append(setters, setter{get: get, index: field.Index})
		})
	}
	return func(args []any) reflect.Value {
		out := reflect.New(t).Elem()
		out.Set(base)
		for _, set := range setters {
			out.FieldByIndex(set.index).Set(set.get(args))
		}
		return out
	}
}

// A helper may modify a map, slice or pointer it receives, or one inside nested
// options. Build a new one for each render instead of sharing it between requests.
func shared(t reflect.Type) bool {
	return slices.Contains([]reflect.Kind{reflect.Map, reflect.Slice, reflect.Pointer, reflect.Interface, reflect.Struct}, t.Kind())
}

func optionField(t reflect.Type, key string) (reflect.StructField, bool) {
	for _, field := range reflect.VisibleFields(t) {
		if !field.IsExported() || field.Anonymous {
			continue
		}
		name := field.Tag.Get("option")
		if name == "" {
			name = naming.Snake(field.Name)
		}
		if name == key {
			return field, true
		}
	}
	return reflect.StructField{}, false
}

// operand reads one argument. It also reports a value whose type changes, which
// the template engine cannot pass by itself. Evaluate x once, since calls nest.
func (s scope) operand(x ast.Expr, want reflect.Type, dynamic *[]string, what string) (get operand, renamed bool) {
	x = ast.Unparen(x)
	switch kind, lit := literalNode(x); kind {
	case dictNode:
		return s.dict(lit, want, dynamic, what), false
	case listNode:
		return s.list(lit, want, dynamic, what), false
	}
	if name, ok := x.(*ast.Ident); ok && name.Name == "nil" {
		if !slices.Contains([]reflect.Kind{reflect.Interface, reflect.Pointer, reflect.Map, reflect.Slice}, want.Kind()) {
			reject("%s expects %v, got nil", what, want)
		}
		return func([]any) reflect.Value { return reflect.Zero(want) }, false
	}
	if c := literal(x); c != nil {
		v, ok := convertConstant(c, want)
		if !ok {
			reject("%s expects %v, got %s", what, want, printGo(x))
		}
		checkLiteral(v, what)
		if want.Kind() == reflect.Pointer {
			return func([]any) reflect.Value {
				fresh, _ := convertConstant(c, want) // Converted once above.
				return fresh
			}, false
		}
		return func([]any) reflect.Value { return v }, false
	}
	v := s.expr(x)
	if !accepts(want, v.typ) {
		reject("%s expects %v, got %v", what, want, v.typ)
	}
	index := len(*dynamic)
	*dynamic = append(*dynamic, v.code)
	return func(args []any) reflect.Value {
		if args[index] == nil {
			return reflect.Zero(want)
		}
		got := reflect.ValueOf(args[index])
		if pointsTo(want, got.Type()) {
			if got.IsNil() {
				return reflect.Zero(want)
			}
			got = got.Elem()
		}
		if got.Type() != want && converts(want, got.Type()) {
			return got.Convert(want)
		}
		if want.Kind() == reflect.Pointer && got.Type() != want && got.Type().AssignableTo(want.Elem()) {
			p := reflect.New(want.Elem())
			p.Elem().Set(got)
			return p
		}
		return got
	}, converts(want, v.typ)
}

func (s scope) dict(lit *ast.CompositeLit, want reflect.Type, dynamic *[]string, what string) operand {
	if isOptions(want) {
		return s.options(lit, want, dynamic, what)
	}
	if want.Kind() == reflect.Struct {
		reject("%s expects %v. A {name: value} group fills helper.Attrs or a type whose name ends in Options", what, want)
	}
	want = groupType(want, reflect.TypeFor[map[string]any]())
	if want.Kind() != reflect.Map || want.Key().Kind() != reflect.String {
		reject("%s expects %v, got a {name: value} group", what, want)
	}
	entries := map[string]operand{}
	pairs(lit, func(key string, x ast.Expr) {
		checkLiteral(reflect.ValueOf(key).Convert(want.Key()), what)
		entries[key], _ = s.operand(x, want.Elem(), dynamic, what+" "+strconv.Quote(key))
	})
	return func(args []any) reflect.Value {
		out := reflect.MakeMapWithSize(want, len(entries))
		for key, get := range entries {
			out.SetMapIndex(reflect.ValueOf(key).Convert(want.Key()), get(args))
		}
		return out
	}
}

func (s scope) list(lit *ast.CompositeLit, want reflect.Type, dynamic *[]string, what string) operand {
	want = groupType(want, reflect.TypeFor[[]any]())
	if want.Kind() != reflect.Slice {
		reject("%s expects %v, got a list", what, want)
	}
	items := make([]operand, len(lit.Elts))
	for i, x := range lit.Elts {
		items[i], _ = s.operand(x, want.Elem(), dynamic, what)
	}
	return func(args []any) reflect.Value {
		out := reflect.MakeSlice(want, len(items), len(items))
		for i, get := range items {
			out.Index(i).Set(get(args))
		}
		return out
	}
}

// groupType picks the Go type of a list or {name: value} group.
func groupType(want, group reflect.Type) reflect.Type {
	if want.Kind() != reflect.Interface || want.NumMethod() != 0 {
		return want
	}
	if known, ok := helperInput(want, group); known && !ok {
		return want // The caller rejects it by name.
	}
	return group
}

// helperInput checks the named inputs that Go sees as any type at all. A field
// that is itself an interface can only be checked when the page renders.
func helperInput(want, got reflect.Type) (known, ok bool) {
	dynamic := got.Kind() == reflect.Interface
	switch want {
	case reflect.TypeFor[helpers.Number]():
		return true, isNumber(got)
	case reflect.TypeFor[helpers.List]():
		return true, dynamic || got.Kind() == reflect.Slice || got.Kind() == reflect.Array
	case reflect.TypeFor[helpers.Content]():
		return true, dynamic || isText(got) || got.Kind() == reflect.Bool
	case reflect.TypeFor[helpers.Tokens]():
		return true, dynamic || isText(got) || slices.Contains(tokenGroups, got)
	case reflect.TypeFor[helpers.Moment]():
		return true, dynamic || slices.Contains(moments, got)
	}
	return false, false
}

var (
	tokenGroups = []reflect.Type{reflect.TypeFor[[]string](), reflect.TypeFor[[]any](), reflect.TypeFor[map[string]bool](), reflect.TypeFor[map[string]any]()}
	moments     = []reflect.Type{reflect.TypeFor[time.Time](), reflect.TypeFor[*time.Time](), reflect.TypeFor[int](), reflect.TypeFor[int64]()}
)

func isText(t reflect.Type) bool {
	k := t.Kind()
	if k == reflect.Pointer && isText(t.Elem()) {
		return true // A nullable column.
	}
	return k == reflect.String || k >= reflect.Int && k <= reflect.Float64 && k != reflect.Uintptr || t.Implements(reflect.TypeFor[fmt.Stringer]())
}

func accepts(want, got reflect.Type) bool {
	if known, ok := helperInput(want, got); known {
		return ok
	}
	return got.AssignableTo(want) || converts(want, got) || want.Kind() == reflect.Pointer && got.AssignableTo(want.Elem())
}

// Money often arrives as a decimal type that marshals to text.
func isNumber(t reflect.Type) bool {
	if t == reflect.TypeFor[time.Time]() {
		return false
	}
	switch k := t.Kind(); {
	case k >= reflect.Int && k <= reflect.Float64 && k != reflect.Uintptr, k == reflect.String:
		return t != htmlType
	case k == reflect.Pointer:
		return isNumber(t.Elem())
	}
	return t.Implements(reflect.TypeFor[encoding.TextMarshaler]()) || t.Implements(reflect.TypeFor[fmt.Stringer]()) || t.Implements(reflect.TypeFor[helpers.Valuer]())
}

// literal evaluates a constant written in the template, or returns nil.
func literal(x ast.Expr) constant.Value {
	switch n := x.(type) {
	case *ast.Ident:
		if n.Name == "true" || n.Name == "false" {
			return constant.MakeBool(n.Name == "true")
		}
	case *ast.BasicLit:
		if n.Kind == token.STRING || n.Kind == token.INT || n.Kind == token.FLOAT {
			return constant.MakeFromLiteral(n.Value, n.Kind, 0)
		}
	case *ast.UnaryExpr:
		if lit, ok := n.X.(*ast.BasicLit); ok && n.Op == token.SUB && (lit.Kind == token.INT || lit.Kind == token.FLOAT) {
			return constant.UnaryOp(token.SUB, literal(lit), 0)
		}
	}
	return nil
}

// checkLiteral lets a named type refuse a value written in a template, once, when the
// template loads.
func checkLiteral(v reflect.Value, what string) {
	for v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	p := reflect.New(v.Type()) // Its method set has those declared on the value too.
	p.Elem().Set(v)
	if checked, ok := p.Interface().(helpers.LiteralChecker); ok {
		if err := checked.CheckLiteral(); err != nil {
			reject("%s: %v", what, err)
		}
	}
}

func convertConstant(c constant.Value, want reflect.Type) (reflect.Value, bool) {
	if want.Kind() == reflect.Pointer {
		v, ok := convertConstant(c, want.Elem())
		if !ok {
			return v, false
		}
		p := reflect.New(want.Elem())
		p.Elem().Set(v)
		return p, true
	}
	out := reflect.New(want).Elem()
	switch k := want.Kind(); {
	case want == htmlType:
		return out, false // Markup must come from a helper that escapes it.
	case k == reflect.Interface && want.NumMethod() == 0:
		return interfaceConstant(c, want)
	case k == reflect.String && c.Kind() == constant.String:
		out.SetString(constant.StringVal(c))
	case k == reflect.Bool && c.Kind() == constant.Bool:
		out.SetBool(constant.BoolVal(c))
	default:
		return out, setNumber(out, c)
	}
	return out, true
}

// setNumber refuses a constant the type cannot hold exactly, except that a
// float rounds as it does in Go.
func setNumber(out reflect.Value, c constant.Value) bool {
	whole := c.Kind() == constant.Int
	if !whole && c.Kind() != constant.Float {
		return false
	}
	switch k := out.Kind(); {
	case k == reflect.Float32 || k == reflect.Float64:
		f, _ := constant.Float64Val(c)
		if out.OverflowFloat(f) {
			return false
		}
		out.SetFloat(f)
		return true
	case !whole:
		return false
	case k >= reflect.Int && k <= reflect.Int64:
		n, exact := constant.Int64Val(c)
		if !exact || out.OverflowInt(n) {
			return false
		}
		out.SetInt(n)
		return true
	case k >= reflect.Uint && k <= reflect.Uint64:
		n, exact := constant.Uint64Val(c)
		if !exact || out.OverflowUint(n) {
			return false
		}
		out.SetUint(n)
		return true
	}
	return false
}

func interfaceConstant(c constant.Value, want reflect.Type) (reflect.Value, bool) {
	out := reflect.New(want).Elem()
	var v any
	switch kind := c.Kind(); {
	case kind == constant.String:
		v = constant.StringVal(c)
	case kind == constant.Bool:
		v = constant.BoolVal(c)
	case kind == constant.Int:
		n, exact := constant.Int64Val(c)
		if !exact {
			return out, false
		}
		v = n
	case kind == constant.Float:
		f, _ := constant.Float64Val(c)
		if math.IsInf(f, 0) {
			return out, false
		}
		v = f
	default:
		return out, false
	}
	if known, ok := helperInput(want, reflect.TypeOf(v)); known && !ok {
		return out, false
	}
	out.Set(reflect.ValueOf(v))
	return out, true
}
