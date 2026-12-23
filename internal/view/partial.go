package view

import (
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"
)

func partialArgs(tag string) (literal, path, input string, wrap bool) {
	tag, wrap = strings.CutSuffix(tag, " do")
	raw, input, ok := strings.Cut(tag, ",")
	raw = strings.TrimSpace(raw)
	name, err := strconv.Unquote(raw)
	if err != nil || raw[0] != '"' || !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\\x00") {
		reject("expected render with a literal partial path")
	}
	input = strings.TrimSpace(input)
	if ok && input == "" {
		reject("expected partial input after comma")
	}
	return raw, name, input, wrap
}

func partialPath(caller, name string, plain bool) string {
	dir, file := path.Split(name)
	if dir == "" {
		dir = path.Dir(caller)
	}
	return path.Join(dir, "_"+file+suffix(plain))
}

func (c *compiler) partial(out *program, caller scope, depth int, tag syntaxTag) error {
	name := partialPath(c.name, tag.partial, c.plain)
	if c.read == nil {
		reject("render requires a view set")
	}
	name, src, err := c.read(name)
	if err != nil {
		return fmt.Errorf("%s: %w", c.location(), err)
	}
	for parent := c; parent != nil; parent = parent.parent {
		if parent.name == name {
			reject("recursive partial %s", name)
		}
	}
	child := compiler{name: name, src: src, read: c.read, parent: c, plain: c.plain}
	// Only explicit input binds data. Caller locals stay in the yielded block.
	inner := caller.empty()
	if tag.expr != nil {
		v := caller.expr(tag.expr)
		local := fmt.Sprintf("$local%d", out.Len())
		out.writeString("{{" + local + " := " + v.code + "}}")
		inner.names["data"] = value{code: local, typ: v.typ}
	}
	if receiver, ok := caller.names["view"]; ok {
		inner.names["view"] = receiver
	}
	if tag.open {
		child.yield = func(target *program) error {
			if target != out {
				reject("yield cannot cross a helper block")
			}
			return c.emit(out, caller, depth, true)
		}
	}
	if err := child.emit(out, inner, depth, false); err != nil {
		return err
	}
	if child.yield != nil {
		reject("missing yield in %s", name)
	}
	return nil
}
