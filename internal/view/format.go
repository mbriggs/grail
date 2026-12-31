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
func Format(name, src string) (string, error) {
	c := compiler{name: name, src: src}
	var out strings.Builder
	var tags []formatTag
	pos := 0
	err := c.walkTags(func(t syntaxTag) {
		out.WriteString(src[pos:t.start])
		start := out.Len()
		out.WriteString(t.formatted())
		tags = append(tags, formatTag{start: start, end: out.Len(), open: t.open, close: t.close})
		pos = t.end
	})
	if err != nil {
		return "", err
	}
	out.WriteString(src[pos:])
	if strings.HasSuffix(name, ".text.grail") {
		return out.String(), nil
	}
	return indentHTML(out.String(), tags), nil
}

func (t syntaxTag) formatted() string {
	var value string
	if t.expr != nil {
		value = printExpression(t.source, t.expr)
	}
	body := t.kind
	switch t.kind {
	case "output":
		return "{{ " + value + " }}"
	case "if", "else if":
		body += " " + value
	case "for":
		body += " " + strings.Join(t.names, ", ") + " in " + value
	case "render":
		body += " " + t.path
		if t.expr != nil {
			body += ", " + value
		}
		if t.open {
			body += " do"
		}
	case "helper":
		// Keep row.Title do without parentheses, as it was written.
		if call, ok := t.expr.(*ast.CallExpr); ok && !call.Lparen.IsValid() {
			value = printExpression(t.source, call.Fun)
		}
		body = value + " do"
		if len(t.names) > 0 {
			body += " |" + strings.Join(t.names, ", ") + "|"
		}
	}
	return "{% " + body + " %}"
}

func printExpression(src string, x ast.Expr) string {
	// ParseExpr discards comments. Keep their original spelling and position.
	if strings.Contains(src, "//") || strings.Contains(src, "/*") || strings.Contains(src, "\n") {
		return src
	}
	return printGroups(x)
}

func printGo(x ast.Expr) string {
	var buf bytes.Buffer
	if err := format.Node(&buf, token.NewFileSet(), x); err != nil {
		reject("%v", err)
	}
	return buf.String()
}

type formatTag struct {
	verbatim    string
	start, end  int
	open, close bool
}

// Mask template syntax so quotes and comparisons inside a tag cannot change
// how the HTML tokenizer reads the surrounding markup.
func htmlTokenizer(src string, tags []formatTag) *html.Tokenizer {
	masked := []byte(src)
	for _, tag := range tags {
		for i := tag.start; i < tag.end; i++ {
			masked[i] = 'x'
		}
		// A conditional attribute can immediately follow the element name.
		if src[tag.start+1] == '%' {
			masked[tag.start] = ' '
		}
	}
	return html.NewTokenizer(bytes.NewReader(masked))
}

func indentHTML(src string, tags []formatTag) string {
	z := htmlTokenizer(src, tags)
	offset := 0

tokens:
	for {
		kind := z.Next()
		end := offset + len(z.Raw())
		tag := formatTag{start: offset, end: end}
		switch kind {
		case html.ErrorToken:
			break tokens
		case html.SelfClosingTagToken, html.CommentToken, html.DoctypeToken:
			// Keep the tag's position without changing indentation depth.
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
			protected = tag.protectedRegion(protected)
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

func (tag formatTag) protectedRegion(protected string) string {
	if tag.verbatim != "" {
		if tag.open && protected == "" {
			protected = tag.verbatim
		}
		if tag.close && protected == tag.verbatim {
			protected = ""
		}
	}
	return protected
}
