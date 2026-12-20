package view

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"html/template"
	"maps"
	"reflect"
	"slices"
	"strings"
	text "text/template"
	"unicode/utf8"
)

type compiler struct {
	read       readView
	parent     *compiler
	yield      func(*program) error
	name, src  string
	pos, start int
	plain      bool
}

// Compile checks a view against concrete types without calling any helpers.
func Compile(name, src string, data, receiver reflect.Type) (*Template, error) {
	c := compiler{name: name, src: src}
	return c.compile(data, receiver)
}

func (c *compiler) compile(data, receiver reflect.Type) (*Template, error) {
	if data == nil {
		return nil, fmt.Errorf("%s: missing data type", c.name)
	}
	t, e := c.body(c.name, rootScope(data, receiver), 0, false)
	if e != nil {
		return nil, e
	}
	return &Template{data, receiver, t}, nil
}

func rootScope(data, receiver reflect.Type) scope {
	s := scope{"data": {code: "$.Data", typ: data}}
	if receiver != nil {
		s["view"] = value{code: "$.View", typ: receiver}
	}
	return s
}

func (c *compiler) compileText(data, receiver reflect.Type) (*text.Template, error) {
	c.plain = true
	var out program
	if err := c.emit(&out, rootScope(data, receiver), 0, false); err != nil {
		return nil, err
	}
	return text.New(c.name).Parse(out.String())
}

func (c *compiler) location() string {
	return c.locationAt(c.start)
}

func (c *compiler) locationAt(start int) string {
	prefix := c.src[:start]
	return fmt.Sprintf("%s:%d:%d", c.name, strings.Count(prefix, "\n")+1, utf8.RuneCountInString(prefix[strings.LastIndexByte(prefix, '\n')+1:])+1)
}

func (c *compiler) tag(close string) string {
	start := c.start + 2
	var quote byte
	for i := start; i < len(c.src); i++ {
		b := c.src[i]
		if quote != 0 {
			if b == '\\' && quote != '`' {
				i++
			} else if b == quote {
				quote = 0
			}
			continue
		}
		if b == '"' || b == '`' {
			quote = b
			continue
		}
		if strings.HasPrefix(c.src[i:], close) {
			c.pos = i + 2
			return strings.TrimSpace(c.src[start:i])
		}
	}
	reject("missing %s", close)
	return ""
}

func expression(src string) ast.Expr {
	x, err := parser.ParseExpr(src)
	if err != nil {
		reject("%v", err)
	}
	return x
}

type branch struct {
	outer     scope
	otherwise bool
	loop      bool
}

func reservedBinding(name string) bool {
	return name == "_" || name == "view" || name == "nil" || name == "len"
}

func (s scope) declare(name string, v value) {
	if !token.IsIdentifier(name) || reservedBinding(name) || s[name].typ != nil {
		reject("invalid binding %q", name)
	}
	s[name] = v
}

func (s scope) loop(tag syntaxTag, pos int) (scope, string) {
	v := s.expr(tag.expr)
	if v.typ.Kind() != reflect.Slice && v.typ.Kind() != reflect.Array {
		reject("loop requires slice or array, got %v", v.typ)
	}
	inner := maps.Clone(s)
	local := fmt.Sprintf("$local%d", pos)
	inner.declare(tag.names[0], value{code: local, typ: v.typ.Elem()})
	return inner, "{{range " + local + " := " + v.code + "}}"
}

// A page and its partials share a single contextual escaping pass.
type program struct {
	strings.Builder
	funcs  template.FuncMap
	blocks map[string]string
	tags   []sourceTag
}

// Contextual escaping sees one expanded template. Keep tag offsets only
// during compilation so errors can follow a partial or yield back to its file.
type sourceTag struct {
	file                *compiler
	generated, original int
}

func (p *program) mark(c *compiler) {
	p.tags = append(p.tags, sourceTag{file: c, generated: p.Len(), original: c.start})
}

func (c *compiler) body(name string, s scope, depth int, nested bool) (*template.Template, error) {
	out := &program{funcs: template.FuncMap{}, blocks: map[string]string{}}
	if err := c.emit(out, s, depth, nested); err != nil {
		return nil, err
	}
	t, err := prepare(name, out.String(), out.funcs, out.blocks)
	if problem, ok := errors.AsType[*template.Error](err); ok && problem.Node != nil {
		pos := int(problem.Node.Position()) - len(validationPrefix)
		for _, tag := range slices.Backward(out.tags) {
			if tag.generated <= pos {
				return nil, fmt.Errorf("%s: %w", tag.file.locationAt(tag.original), err)
			}
		}
	}
	return t, err
}

func (c *compiler) catchDiagnostic(err *error) {
	if p := recover(); p != nil {
		if d, ok := p.(diagnostic); ok {
			*err = fmt.Errorf("%s: %s", c.location(), d)
			return
		}
		panic(p)
	}
}

func (c *compiler) emit(out *program, s scope, depth int, nested bool) (err error) {
	defer c.catchDiagnostic(&err)
	var branches []branch
	for c.pos < len(c.src) {
		start := c.pos
		tag, ok := c.nextTag()
		if !ok {
			out.literal(c.src[start:])
			break
		}
		out.literal(c.src[start:tag.start])
		out.mark(c)
		switch tag.kind {
		case "if":
			branches = append(branches, branch{outer: s})
			out.writeString("{{if " + s.condition(tag.expr) + "}}")
		case "else if":
			if !canElseIf(branches) {
				reject("unexpected else if")
			}
			out.writeString("{{else if " + s.condition(tag.expr) + "}}")
		case "for":
			branches = append(branches, branch{outer: s, loop: true})
			var code string
			s, code = s.loop(tag, out.Len())
			out.writeString(code)
		case "else":
			s = enterElse(branches)
			out.writeString("{{else}}")
		case "end":
			if len(branches) == 0 {
				if !nested {
					reject("unexpected end")
				}
				return nil
			}
			s = branches[len(branches)-1].outer
			branches = branches[:len(branches)-1]
			out.writeString("{{end}}")
		default:
			if err := c.emitContent(out, s, depth, tag); err != nil {
				return err
			}
		}
	}
	if nested || len(branches) > 0 {
		reject("missing end")
	}
	return nil
}

// A block executes as its own template. Pass live range and partial variables alongside
// the helper's arguments so its body sees the same lexical environment.
func (s scope) capture(depth int) (scope, []string) {
	inner := maps.Clone(s)
	var locals []string
	for name, v := range s {
		if strings.HasPrefix(v.code, "$local") {
			locals = append(locals, name)
		}
	}
	slices.Sort(locals)
	for i, name := range locals {
		v := s[name]
		locals[i] = v.code
		inner[name] = argument(depth+i, v.typ)
	}
	return inner, locals
}

func argument(index int, typ reflect.Type) value {
	return value{code: fmt.Sprintf("(index $.Args %d)", index), typ: typ}
}

func blockCall(tag string) (string, *ast.CallExpr, []string) {
	var names []string
	if strings.HasSuffix(tag, "|") {
		i := strings.LastIndex(tag[:len(tag)-1], "|")
		if i < 0 {
			reject("missing block parameters")
		}
		names = strings.Split(tag[i+1:len(tag)-1], ",")
		tag = strings.TrimSpace(tag[:i])
	}
	src, ok := strings.CutSuffix(tag, " do")
	if !ok {
		reject("expected block call ending in do")
	}
	call, ok := expression(src).(*ast.CallExpr)
	if !ok {
		reject("expected block method")
	}
	return src, call, names
}

func (c *compiler) block(s scope, depth int, tag syntaxTag, id string, funcs template.FuncMap) (string, error) {
	call, names := tag.expr.(*ast.CallExpr), tag.names
	m, r, args := s.method(call, true)
	sig := m.Type.In(m.Type.NumIn() - 1)
	if !returnsHTML(m.Type) || sig.Kind() != reflect.Func || sig.IsVariadic() || !returnsHTML(sig) {
		reject("invalid block signature for %s", m.Name)
	}
	if len(names) != sig.NumIn() {
		reject("%s yields %d values", m.Name, sig.NumIn())
	}
	inner, locals := s.capture(depth)
	depth += len(locals)
	for i, raw := range names {
		inner.declare(strings.TrimSpace(raw), argument(depth+i, sig.In(i)))
	}
	body, err := c.body(c.location(), inner, depth+len(names), true)
	if err != nil {
		return "", err
	}
	funcs[id] = bind(body, m, len(locals))
	return "{{" + id + " $ " + r.code + " " + strings.Join(locals, " ") + args + "}}", nil
}

func (c *compiler) emitContent(out *program, s scope, depth int, tag syntaxTag) error {
	switch tag.kind {
	case "output":
		v := s.expr(tag.expr)
		out.writeString("{{" + v.code + "}}")
	case "render":
		if err := c.partial(out, s, depth, tag); err != nil {
			return err
		}
	case "yield":
		if c.yield == nil {
			reject("unexpected yield")
		}
		yield := c.yield
		c.yield = nil
		if err := yield(out); err != nil {
			return err
		}
	case "helper":
		if c.plain {
			reject("HTML block helpers cannot render plain text")
		}
		id := fmt.Sprintf("block%d", out.Len())
		out.blocks[id] = c.location()
		code, err := c.block(s, depth, tag, id, out.funcs)
		if err != nil {
			return err
		}
		out.writeString(code)
	}
	return nil
}

func canElseIf(branches []branch) bool {
	if len(branches) == 0 {
		return false
	}
	top := branches[len(branches)-1]
	return !top.otherwise && !top.loop
}

func enterElse(branches []branch) scope {
	if len(branches) == 0 || branches[len(branches)-1].otherwise {
		reject("unexpected else")
	}
	top := &branches[len(branches)-1]
	top.otherwise = true
	return top.outer
}

// The embedded strings.Builder has no failing writes.
func (p *program) writeString(s string) { _, _ = p.Builder.WriteString(s) }

// literal rejects action delimiters synthesized across expanded source boundaries.
func (p *program) literal(s string) {
	if strings.HasSuffix(p.String(), "{") && strings.HasPrefix(s, "{") {
		reject("template action delimiter crosses a source boundary")
	}
	p.writeString(s)
}
