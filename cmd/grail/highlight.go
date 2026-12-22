package main

import (
	"go/scanner"
	"go/token"
	"path"
	"strings"

	"golang.org/x/net/html"
)

// Highlight classes name the page's styles. Zero is plain text.
const (
	inComment  = 'c'
	inFunction = 'f'
	inKeyword  = 'k'
	inNumber   = 'n'
	inString   = 's'
	inType     = 't'
)

type piece struct {
	Text  string
	Class string
}

// highlighted holds one class for each byte of a source file. The files it
// reads are often broken, so it colors what it recognizes and never fails.
type highlighted struct {
	src     string
	classes []byte
}

func highlight(name, src string) highlighted {
	h := highlighted{src: src, classes: make([]byte, len(src))}
	switch {
	case path.Ext(name) == ".go":
		h.code(0, len(src), nil)
	case strings.HasSuffix(name, ".grail"):
		h.template(!strings.HasSuffix(name, ".text.grail"))
	}
	return h
}

// pieces groups the bytes in a range by class.
func (h highlighted) pieces(start, end int) []piece {
	var out []piece
	for start < end {
		at := start + 1
		for at < end && h.classes[at] == h.classes[start] {
			at++
		}
		p := piece{Text: h.src[start:at]}
		if class := h.classes[start]; class != 0 {
			p.Class = string(rune(class))
		}
		out = append(out, p)
		start = at
	}
	return out
}

func (h highlighted) paint(start, end int, class byte) {
	for i := max(start, 0); i < min(end, len(h.classes)); i++ {
		h.classes[i] = class
	}
}

var templateWords = map[string]bool{"do": true, "end": true, "in": true, "render": true, "yield": true}

// code colors Go tokens. Template tags add their own keywords.
func (h highlighted) code(start, end int, words map[string]bool) {
	src := []byte(h.src[start:end])
	file := token.NewFileSet().AddFile("", -1, len(src))
	var s scanner.Scanner
	s.Init(file, src, func(token.Position, string) {}, scanner.ScanComments)
	previous, name, nameEnd := token.ILLEGAL, 0, 0
	for {
		pos, tok, text := s.Scan()
		if tok == token.EOF {
			return
		}
		at := start + file.Offset(pos)
		switch {
		case tok == token.SEMICOLON && text != ";":
			// The scanner inserted it at a line's end.
		case tok == token.LPAREN && previous == token.IDENT && h.classes[name] == 0:
			h.paint(name, nameEnd, inFunction)
		case tok == token.IDENT:
			name, nameEnd = at, at+len(text)
			if previous != token.PERIOD {
				h.paint(name, nameEnd, identClass(text, words))
			}
		default:
			h.paint(at, at+tokenLength(h.src[at:end], text), tokenClass(tok))
		}
		previous = tok
	}
}

// tokenLength measures a token in the source. The scanner drops carriage
// returns from the text of comments and raw strings.
func tokenLength(src, text string) int {
	closer := ""
	switch {
	case strings.HasPrefix(text, "`"):
		closer = "`"
	case strings.HasPrefix(text, "/*"):
		closer = "*/"
	case strings.HasPrefix(text, "//"):
		if n := strings.IndexByte(src, '\n'); n >= 0 {
			return n
		}
		return len(src)
	default:
		return len(text)
	}
	if n := strings.Index(src[len(closer):], closer); n >= 0 {
		return n + 2*len(closer)
	}
	return len(src)
}

func identClass(name string, words map[string]bool) byte {
	switch name {
	case "any", "bool", "byte", "error", "float32", "float64", "int", "int16", "int32", "int64", "int8", "rune", "string",
		"uint", "uint16", "uint32", "uint64", "uint8", "uintptr":
		return inType
	case "false", "iota", "nil", "true":
		return inNumber
	}
	if words[name] {
		return inKeyword
	}
	return 0
}

func tokenClass(tok token.Token) byte {
	switch {
	case tok == token.COMMENT:
		return inComment
	case tok == token.STRING || tok == token.CHAR:
		return inString
	case tok.IsLiteral():
		return inNumber
	case tok.IsKeyword():
		return inKeyword
	}
	return 0
}

// template colors markup first, with its tags masked so that a quote or
// comparison inside one cannot change how the markup reads.
func (h highlighted) template(markup bool) {
	type tag struct{ start, end int }
	var tags []tag
	masked := []byte(h.src)
	for at := 0; at < len(h.src); {
		i := strings.IndexByte(h.src[at:], '{')
		if i < 0 {
			break
		}
		at += i
		closer := map[bool]string{true: "}}", false: "%}"}[strings.HasPrefix(h.src[at:], "{{")]
		if closer == "%}" && !strings.HasPrefix(h.src[at:], "{%") {
			at++
			continue
		}
		// An unfinished tag ends with its line.
		end := len(h.src)
		if n := strings.IndexByte(h.src[at:], '\n'); n >= 0 {
			end = at + n
		}
		if n := closing(h.src[at+2:], closer); n >= 0 {
			end = at + 2 + n + 2
		}
		tags = append(tags, tag{at, end})
		for j := at; j < end; j++ {
			masked[j] = 'x'
		}
		if closer == "%}" {
			masked[at] = ' ' // A conditional attribute can follow the element name.
		}
		at = end
	}
	if markup {
		h.markup(masked)
	}
	for _, t := range tags {
		h.paint(t.start, t.end, 0)
		h.paint(t.start, t.start+2, inKeyword)
		inner := t.end
		if text := h.src[t.start+2 : t.end]; strings.HasSuffix(text, "}}") || strings.HasSuffix(text, "%}") {
			inner -= 2
			h.paint(inner, t.end, inKeyword)
		}
		h.code(t.start+2, inner, templateWords)
	}
}

// closing finds the end of a tag, skipping any inside a string. It gives up
// at the next tag or an unfinished string, so a file full of unfinished tags
// is still read only once.
func closing(src, closer string) int {
	var quote byte
	for i := 0; i < len(src); i++ {
		switch c := src[i]; {
		case c == '\\' && quote == '"':
			i++
		case c == '\n' && quote == '"':
			return -1
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '`':
			quote = c
		case strings.HasPrefix(src[i:], closer):
			return i
		case strings.HasPrefix(src[i:], "{{") || strings.HasPrefix(src[i:], "{%"):
			return -1
		}
	}
	return -1
}

func (h highlighted) markup(masked []byte) {
	z := html.NewTokenizer(strings.NewReader(string(masked)))
	for at := 0; ; {
		kind := z.Next()
		end := at + len(z.Raw())
		switch kind {
		case html.ErrorToken:
			return
		case html.TextToken:
		case html.CommentToken, html.DoctypeToken:
			h.paint(at, end, inComment)
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			h.element(masked, at, end)
		}
		at = end
	}
}

// element colors one tag's name, attribute names and quoted values.
func (h highlighted) element(masked []byte, at, end int) {
	class := byte(inFunction)
	for at < end {
		switch c := masked[at]; {
		case c == '"' || c == '\'':
			start := at
			for at++; at < end && masked[at] != c; at++ {
			}
			at++
			h.paint(start, min(at, end), inString)
		case strings.IndexByte("<>/= \t\r\n", c) >= 0:
			at++
		default:
			start := at
			for at < end && strings.IndexByte("<>/= \t\r\n\"'", masked[at]) < 0 {
				at++
			}
			h.paint(start, at, class)
			class = inType
		}
	}
}
