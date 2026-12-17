package view

import (
	"bytes"
	"go/ast"
	"go/format"
	"go/token"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

// Format formats template syntax without needing the application's Go types.
func Format(name, src string) (result string, err error) {
	c := compiler{name: name, src: src}
	defer c.catchDiagnostic(&err)
	var out strings.Builder
	var blocks []string
	var tags []formatTag
	for c.pos < len(src) {
		i := strings.IndexByte(src[c.pos:], '{')
		if i < 0 {
			out.WriteString(src[c.pos:])
			break
		}
		c.start = c.pos + i
		out.WriteString(src[c.pos:c.start])
		tag := formatTag{start: out.Len()}
		switch {
		case strings.HasPrefix(src[c.start:], "{{"):
			out.WriteString("{{ " + formatExpression(c.tag("}}")) + " }}")
		case strings.HasPrefix(src[c.start:], "{%"):
			body := formatDirective(c.tag("%}"), &blocks, &tag)
			out.WriteString("{% " + body + " %}")
		default:
			out.WriteByte('{')
			c.pos = c.start + 1
			continue
		}
		tag.end = out.Len()
		tags = append(tags, tag)
	}
	if len(blocks) > 0 {
		reject("missing end")
	}
	if strings.HasSuffix(name, ".text.grail") {
		return out.String(), nil
	}
	return indentHTML(out.String(), tags), nil
}

func formatExpression(src string) string {
	src = strings.TrimSpace(src)
	return printExpression(src, expression(src))
}

func printExpression(src string, x ast.Expr) string {
	// ParseExpr discards comments. Keep their original spelling and position.
	if strings.Contains(src, "//") || strings.Contains(src, "/*") || strings.Contains(src, "\n") {
		return src
	}
	var buf bytes.Buffer
	if err := format.Node(&buf, token.NewFileSet(), x); err != nil {
		reject("%v", err)
	}
	return buf.String()
}

func binding(src string) string {
	name := strings.TrimSpace(src)
	if !token.IsIdentifier(name) {
		reject("invalid binding %q", name)
	}
	return name
}

func formatDirective(body string, stack *[]string, tag *formatTag) string {
	kind, rest, _ := strings.Cut(body, " ")
	rest = strings.TrimSpace(rest)
	switch kind {
	case "yield":
		if rest != "" {
			reject("unexpected yield arguments")
		}
		return kind
	case "end", "else":
		i := len(*stack) - 1
		if i < 0 {
			reject("unexpected %s", kind)
		}
		tag.close = true
		if kind == "end" {
			if rest != "" {
				reject("unexpected end arguments")
			}
			*stack = (*stack)[:i]
			return kind
		}
		top := (*stack)[i]
		if top != "if" && top != "for" {
			reject("unexpected else")
		}
		tag.open = true
		if rest == "" {
			(*stack)[i] = "else"
			return kind
		}
		if top != "if" || !strings.HasPrefix(rest, "if ") {
			reject("unexpected else if")
		}
		return "else if " + formatExpression(rest[3:])
	}
	tag.open = true
	*stack = append(*stack, kind)
	switch kind {
	case "if":
		return "if " + formatExpression(rest)
	case "for":
		name, input, ok := strings.Cut(rest, " in ")
		if !ok {
			reject("expected for name in collection")
		}
		return "for " + binding(name) + " in " + formatExpression(input)
	case "render":
		path, _, value, wrap := partialArgs(rest)
		result := "render " + path
		if value != "" {
			result += ", " + formatExpression(value)
		}
		if wrap {
			return result + " do"
		}
		tag.open = false
		*stack = (*stack)[:len(*stack)-1]
		return result
	default:
		src, call, names := blockCall(body)
		result := printExpression(strings.TrimSpace(src), call) + " do"
		if len(names) > 0 {
			for i, name := range names {
				names[i] = binding(name)
			}
			result += " |" + strings.Join(names, ", ") + "|"
		}
		return result
	}
}

type formatTag struct {
	start, end  int
	open, close bool
	verbatim    string
}

// Mask template syntax so quotes and comparisons inside a tag cannot change
// how the HTML tokenizer reads the surrounding markup.
func indentHTML(src string, tags []formatTag) string {
	masked := []byte(src)
	for _, tag := range tags {
		for i := tag.start; i < tag.end; i++ {
			masked[i] = 'x'
		}
	}
	z := html.NewTokenizer(bytes.NewReader(masked))
	offset := 0

	for {
		kind := z.Next()
		end := offset + len(z.Raw())
		if kind == html.ErrorToken {
			break
		}
		tag := formatTag{start: offset, end: end}
		switch kind {
		case html.StartTagToken, html.EndTagToken:
			raw, _ := z.TagName()
			name := string(raw)
			switch name {
			case "pre", "script", "style", "textarea", "title", "xmp":
				tag.verbatim = name
			}
			switch name {
			case "area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "param", "source", "track", "wbr":
			default:
				tag.open = kind == html.StartTagToken
				tag.close = kind == html.EndTagToken
			}
		case html.TextToken:
			offset = end
			continue
		}
		tags = append(tags, tag)
		offset = end
	}
	slices.SortFunc(tags, func(a, b formatTag) int { return a.start - b.start })
	return indentLines(src, tags)
}

func indentLines(src string, tags []formatTag) string {
	var out strings.Builder
	depth, offset, protectedUntil := 0, 0, 0
	var protected string
	for line := range strings.SplitAfterSeq(src, "\n") {
		body := strings.TrimLeft(line, " \t")
		first := offset + len(line) - len(body)
		end := offset + len(line)
		indent := depth
		keep := protected != "" || offset < protectedUntil
		for len(tags) > 0 && tags[0].start < end {
			tag := tags[0]
			tags = tags[1:]
			protectedUntil = max(protectedUntil, tag.end)
			if tag.close {
				depth = max(0, depth-1)
				if tag.start == first {
					indent = depth
				}
			}
			if tag.open {
				depth++
			}
			if tag.verbatim != "" {
				if tag.open && protected == "" {
					protected = tag.verbatim
				}
				if tag.close && protected == tag.verbatim {
					protected = ""
				}
			}
		}
		if keep || body == "" || body == "\n" || body == "\r\n" {
			out.WriteString(line)
		} else {
			out.WriteString(strings.Repeat("\t", indent))
			out.WriteString(body)
		}
		offset = end
	}
	return out.String()
}
