package view

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"html/template"
	"maps"
	"reflect"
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
	s := scope{"data": {".Data", data}}
	if receiver != nil {
		s["view"] = value{".View", receiver}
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

func (c *compiler) body(name string, s scope, depth int, nested bool) (*template.Template, error) {
	funcs := template.FuncMap{}
	blocks := map[string]string{}
	var out strings.Builder
	var branches []bool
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
				v := s.expr(expression(tag[3:]))
				if v.typ.Kind() != reflect.Bool {
					reject("condition requires bool")
				}
				branches = append(branches, false)
				out.WriteString("{{if " + v.code + "}}")
			case tag == "else":
				if len(branches) == 0 || branches[len(branches)-1] {
					reject("unexpected else")
				}
				branches[len(branches)-1] = true
				out.WriteString("{{else}}")
			case tag == "end":
				if len(branches) == 0 {
					if !nested {
						reject("unexpected end")
					}
					return prepare(name, out.String(), funcs, blocks)
				}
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
	inner := maps.Clone(s)
	for i, raw := range names {
		name := strings.TrimSpace(raw)
		if !token.IsIdentifier(name) || name == "_" || name == "view" || inner[name].typ != nil {
			reject("invalid block binding %q", name)
		}
		inner[name] = value{fmt.Sprintf("(index .Args %d)", depth+i), sig.In(i)}
	}
	body, err := c.body(c.location(), inner, depth+len(names), true)
	if err != nil {
		return "", err
	}
	funcs[id] = bind(body, m)
	return "{{" + id + " . " + r.code + args + "}}", nil
}
