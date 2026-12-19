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

func (c *compiler) partial(out *program, caller scope, depth int, tag string) error {
	_, name, input, wrap := partialArgs(tag)
	name = partialPath(c.name, name, c.plain)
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
	inner := scope{}
	if input != "" {
		v := caller.expr(expression(input))
		local := fmt.Sprintf("$local%d", out.Len())
		out.WriteString("{{" + local + " := " + v.code + "}}")
		inner["data"] = value{local, v.typ}
	}
	if receiver, ok := caller["view"]; ok {
		inner["view"] = receiver
	}
	if wrap {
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
