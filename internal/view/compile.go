package view

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"html/template"
	"maps"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
)

type compiler struct {
	name, src  string
	pos, start int
}

// Compile checks a view against concrete types without calling any helpers.
func Compile(name, src string, data, receiver reflect.Type) (result *Template, err error) {
	c := compiler{name: name, src: src}
	defer func() {
		if p := recover(); p != nil {
			if d, ok := p.(diagnostic); ok {
				err = fmt.Errorf("%s: %s", c.location(), d)
				return
			}
			panic(p)
		}
	}()
	if data == nil {
		return nil, fmt.Errorf("%s: missing data type", name)
	}
	s := scope{"data": {"$.Data", data}}
	if receiver != nil {
		s["view"] = value{"$.View", receiver}
	}
	t, e := c.body(name, s, 0, false)
	if e != nil {
		return nil, e
	}
	return &Template{data, receiver, t}, nil
}

func (c *compiler) location() string {
	prefix := c.src[:c.start]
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

func (s scope) declare(name string, v value) {
	if !token.IsIdentifier(name) || name == "_" || name == "view" || name == "nil" || name == "len" || s[name].typ != nil {
		reject("invalid binding %q", name)
	}
	s[name] = v
}

func (s scope) loop(tag string, pos int) (scope, string) {
	name, src, ok := strings.Cut(tag, " in ")
	if !ok {
		reject("expected for name in collection")
	}
	v := s.expr(expression(src))
	if v.typ.Kind() != reflect.Slice && v.typ.Kind() != reflect.Array {
		reject("loop requires slice or array, got %v", v.typ)
	}
	inner := maps.Clone(s)
	local := fmt.Sprintf("$row%d", pos)
	inner.declare(strings.TrimSpace(name), value{local, v.typ.Elem()})
	return inner, "{{range " + local + " := " + v.code + "}}"
}

func (c *compiler) body(name string, s scope, depth int, nested bool) (*template.Template, error) {
	funcs := template.FuncMap{}
	blocks := map[string]string{}
	var out strings.Builder
	var branches []branch
	for c.pos < len(c.src) {
		c.start = c.pos
		switch {
		case strings.HasPrefix(c.src[c.pos:], "{{"):
			v := s.expr(expression(c.tag("}}")))
			out.WriteString("{{" + v.code + "}}")
		case strings.HasPrefix(c.src[c.pos:], "{%"):
			tag := c.tag("%}")
			switch {
			case strings.HasPrefix(tag, "if "):
				branches = append(branches, branch{outer: s})
				out.WriteString("{{if " + s.condition(expression(tag[3:])) + "}}")
			case strings.HasPrefix(tag, "else if "):
				if len(branches) == 0 || branches[len(branches)-1].otherwise || branches[len(branches)-1].loop {
					reject("unexpected else if")
				}
				out.WriteString("{{else if " + s.condition(expression(tag[8:])) + "}}")
			case strings.HasPrefix(tag, "for "):
				branches = append(branches, branch{outer: s, loop: true})
				var code string
				s, code = s.loop(tag[4:], c.start)
				out.WriteString(code)
			case tag == "else":
				if len(branches) == 0 || branches[len(branches)-1].otherwise {
					reject("unexpected else")
				}
				s = branches[len(branches)-1].outer
				branches[len(branches)-1].otherwise = true
				out.WriteString("{{else}}")
			case tag == "end":
				if len(branches) == 0 {
					if !nested {
						reject("unexpected end")
					}
					return prepare(name, out.String(), funcs, blocks)
				}
				s = branches[len(branches)-1].outer
				branches = branches[:len(branches)-1]
				out.WriteString("{{end}}")
			default:
				id := fmt.Sprintf("block%d", c.start)
				blocks[id] = c.location()
				code, err := c.block(s, depth, tag, id, funcs)
				if err != nil {
					return nil, err
				}
				out.WriteString(code)
			}
		default:
			out.WriteByte(c.src[c.pos])
			c.pos++
		}
	}
	if nested || len(branches) > 0 {
		reject("missing end")
	}
	return prepare(name, out.String(), funcs, blocks)
}

// A block executes as its own template. Pass live range variables alongside
// the helper's arguments so its body sees the same lexical environment.
func (s scope) capture(depth int) (scope, []string) {
	inner := maps.Clone(s)
	var locals []string
	for name, v := range s {
		if strings.HasPrefix(v.code, "$row") {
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
	return value{fmt.Sprintf("(index $.Args %d)", index), typ}
}

func (c *compiler) block(s scope, depth int, tag, id string, funcs template.FuncMap) (string, error) {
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
