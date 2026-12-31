package view

import (
	"go/ast"
	"go/token"
	"strings"
)

// syntaxTag holds the syntax shared by compilation, fmt and lint. Offsets refer
// to the original source, even when a formatter changes the tag's width.
type syntaxTag struct {
	expr          ast.Expr
	kind          string
	source        string
	path, partial string
	names         []string
	start, end    int
	open, close   bool
}

// nextTag leaves the cursor just past a tag so a helper or partial can
// consume its own nested body before the caller resumes scanning.
func (c *compiler) nextTag() (syntaxTag, bool) {
	for c.pos < len(c.src) {
		i := strings.IndexByte(c.src[c.pos:], '{')
		if i < 0 {
			break
		}
		c.start = c.pos + i
		t := syntaxTag{start: c.start}
		switch {
		case strings.HasPrefix(c.src[c.start:], "{{"):
			t.kind = "output"
			t.source = c.tag("}}")
		case strings.HasPrefix(c.src[c.start:], "{%"):
			t.directive(c.tag("%}"))
		default:
			c.pos = c.start + 1
			continue
		}
		t.end = c.pos
		switch t.kind {
		case "render":
			if t.source != "" {
				t.expr = expression(t.source)
			}
		case "output", "if", "else if", "for":
			t.source = strings.TrimSpace(t.source)
			t.expr = expression(t.source)
		}
		return t, true
	}
	c.pos = len(c.src)
	return syntaxTag{}, false
}

func (c *compiler) walkTags(visit func(syntaxTag)) (err error) {
	defer c.catchDiagnostic(&err)
	var stack []syntaxTag
	for {
		t, ok := c.nextTag()
		if !ok {
			break
		}
		if t.close {
			i := len(stack) - 1
			if i < 0 {
				reject("unexpected %s", t.kind)
			}
			top := stack[i].kind
			conditional := top == "if" || top == "else if"
			loopElse := top == "for" && t.kind == "else"
			if t.kind != "end" && !conditional && !loopElse {
				reject("unexpected %s", t.kind)
			}
			stack = stack[:i]
		}
		if t.open {
			stack = append(stack, t)
		}
		visit(t)
	}
	if len(stack) > 0 {
		c.start = stack[len(stack)-1].start
		reject("missing end")
	}
	return nil
}

func (t *syntaxTag) directive(body string) {
	kind, rest, _ := strings.Cut(body, " ")
	rest = strings.TrimSpace(rest)
	t.kind = kind
	switch kind {
	case "yield", "end":
		if rest != "" {
			reject("unexpected %s arguments", kind)
		}
		t.close = kind == "end"
	case "else":
		t.open, t.close = true, true
		if rest != "" {
			if !strings.HasPrefix(rest, "if ") {
				reject("unexpected else if")
			}
			t.kind = "else if"
			t.source = rest[3:]
		}
	case "if":
		t.open = true
		t.source = rest
	case "for":
		name, input, ok := strings.Cut(rest, " in ")
		if !ok {
			reject("expected for name in collection")
		}
		t.open = true
		if t.names = strings.Split(name, ","); len(t.names) > 2 {
			reject("a loop names a value, or an index and a value")
		}
		t.source = input
	case "render":
		t.path, t.partial, t.source, t.open = partialArgs(rest)
	default:
		t.kind = "helper"
		t.open = true
		t.source, t.expr, t.names = blockCall(body)
		t.source = strings.TrimSpace(t.source)
	}
	for i, raw := range t.names {
		name := strings.TrimSpace(raw)
		if !token.IsIdentifier(name) {
			reject("invalid binding %q", name)
		}
		t.names[i] = name
	}
}
