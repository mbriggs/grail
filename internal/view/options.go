package view

import (
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"slices"
	"strconv"
	"strings"

	helpers "github.com/mbriggs/grail/helper"
)

// Templates accept Go expressions plus named options at the end of a call, as in
// LinkTo("Edit", path, class: "btn", data: {turbo_frame: "_top"}). Rewrite those
// into composite literals so one parser and one tree serve the compiler,
// formatter and linter. A brace after a name is rejected, so templates cannot
// write these literals themselves.
const (
	optionsNode = "options"
	dictNode    = "dict"
	listNode    = "list"
)

func expression(src string) ast.Expr {
	if strings.ContainsAny(src, ":{[") {
		src = rewriteOptions(src)
	}
	x, err := parser.ParseExpr(src)
	if err != nil {
		reject("%v", err)
	}
	return x
}

type optionToken struct {
	text string
	kind token.Token
}

func (t optionToken) name() bool {
	return t.kind == token.IDENT || t.kind == token.STRING || t.kind.IsKeyword()
}

func scanOptions(src string) []optionToken {
	var s scanner.Scanner
	var failure string
	file := token.NewFileSet().AddFile("", -1, len(src))
	s.Init(file, []byte(src), func(_ token.Position, message string) {
		if failure == "" {
			failure = message
		}
	}, 0)
	var tokens []optionToken
	for {
		_, kind, text := s.Scan()
		if kind == token.EOF {
			break
		}
		if kind == token.SEMICOLON {
			if text == ";" {
				reject("unexpected ;")
			}
			continue // The scanner adds one at the end of a line.
		}
		if text == "" {
			text = kind.String()
		}
		tokens = append(tokens, optionToken{text: text, kind: kind})
	}
	if failure != "" {
		reject("%s", failure)
	}
	return tokens
}

// Each open bracket records what its commas separate.
type optionFrame struct {
	close   token.Token
	named   bool // Accepts name: value pairs.
	options bool
}

type optionRewriter struct {
	out    strings.Builder
	tokens []optionToken
	frames []optionFrame
	at     int
}

func rewriteOptions(src string) string {
	r := &optionRewriter{tokens: scanOptions(src)}
	for r.at < len(r.tokens) {
		if !r.name() {
			r.checkValue()
			r.token()
		}
		r.at++
	}
	return r.out.String()
}

func (r *optionRewriter) frame() *optionFrame {
	if len(r.frames) == 0 {
		return nil
	}
	return &r.frames[len(r.frames)-1]
}

func (r *optionRewriter) follows(kinds ...token.Token) bool {
	return r.at > 0 && slices.Contains(kinds, r.tokens[r.at-1].kind)
}

// starts reports whether this token begins an argument or entry.
func (r *optionRewriter) starts() bool {
	return r.at == 0 || r.follows(token.LPAREN, token.LBRACE, token.LBRACK, token.COMMA)
}

// name consumes the name and colon of a pair.
func (r *optionRewriter) name() bool {
	t := r.tokens[r.at]
	if !r.starts() || !t.name() || r.at+1 == len(r.tokens) || r.tokens[r.at+1].kind != token.COLON {
		return false
	}
	frame := r.frame()
	if frame == nil || !frame.named {
		reject("%s: expects a method call or a {name: value} group", t.text)
	}
	if frame.close == token.RPAREN && !frame.options {
		r.out.WriteString(optionsNode + "{")
		frame.options = true
	}
	key := t.text
	if t.kind == token.STRING {
		var err error
		if key, err = strconv.Unquote(key); err != nil {
			reject("%v", err)
		}
	}
	r.out.WriteString(strconv.Quote(key) + ": ")
	r.at++
	return true
}

// checkValue rejects a bare value where only pairs may appear.
func (r *optionRewriter) checkValue() {
	frame, t := r.frame(), r.tokens[r.at]
	if frame == nil || !r.starts() || t.kind == frame.close {
		return
	}
	if frame.options || frame.close == token.RBRACE {
		reject("expected name: value, got %s", t.text)
	}
}

func (r *optionRewriter) token() {
	t := r.tokens[r.at]
	switch kind := t.kind; {
	case kind == token.COLON:
		reject("unexpected :")
	case kind == token.LPAREN:
		r.frames = append(r.frames, optionFrame{close: token.RPAREN, named: r.follows(token.IDENT, token.RPAREN)})
	case kind == token.LBRACE:
		r.group(t)
		r.out.WriteString(dictNode)
		r.frames = append(r.frames, optionFrame{close: token.RBRACE, named: true})
	case kind == token.LBRACK:
		r.group(t)
		r.out.WriteString(listNode + "{")
		r.frames = append(r.frames, optionFrame{close: token.RBRACK})
		return
	case kind == token.RPAREN, kind == token.RBRACE, kind == token.RBRACK:
		r.close(t)
		return
	}
	r.out.WriteString(t.text + " ")
}

// group checks that a brace or bracket opens a value inside a call.
func (r *optionRewriter) group(t optionToken) {
	if len(r.frames) == 0 || !r.starts() && !r.follows(token.COLON) {
		reject("unsupported expression: unexpected %s", t.text)
	}
}

func (r *optionRewriter) close(t optionToken) {
	frame := r.frame()
	if frame == nil || frame.close != t.kind {
		reject("unexpected %s", t.text)
	}
	if frame.options {
		r.out.WriteString("}")
	}
	text := t.text
	if t.kind == token.RBRACK {
		text = "}" // A list is a composite literal by now.
	}
	r.out.WriteString(text + " ")
	r.frames = r.frames[:len(r.frames)-1]
}

// literalNode returns the kind of a group written in the template.
func literalNode(x ast.Expr) (string, *ast.CompositeLit) {
	lit, ok := x.(*ast.CompositeLit)
	if !ok {
		return "", nil
	}
	id, ok := lit.Type.(*ast.Ident)
	if !ok {
		return "", nil
	}
	return id.Name, lit
}

// callOptions separates a call's named options from its positional arguments.
func callOptions(call *ast.CallExpr) ([]ast.Expr, *ast.CompositeLit) {
	if n := len(call.Args); n > 0 {
		if kind, lit := literalNode(call.Args[n-1]); kind == optionsNode {
			return call.Args[:n-1], lit
		}
	}
	return call.Args, nil
}

// pairs visits the entries of an options or dictionary group.
func pairs(lit *ast.CompositeLit, visit func(string, ast.Expr)) {
	seen := map[string]bool{}
	for _, element := range lit.Elts {
		pair := element.(*ast.KeyValueExpr) // rewriteOptions writes only pairs.
		key, _ := strconv.Unquote(pair.Key.(*ast.BasicLit).Value)
		if key == "" || seen[key] {
			reject("empty or duplicate option %q", key)
		}
		seen[key] = true
		visit(key, pair.Value)
	}
}

// checkNames rejects names that cannot become attributes. The names in a class:
// group are not attributes, so class: {online: true} is fine.
func checkNames(option string, x ast.Expr) {
	checkEvent(option)
	kind, group := literalNode(x)
	if kind != dictNode {
		return
	}
	switch option {
	case "attrs":
		pairs(group, func(name string, _ ast.Expr) {
			checkEvent(name)
			if err := helpers.CheckAttribute(name); err != nil {
				reject("%v", err)
			}
		})
	case "data", "aria":
		// data: {turbo_frame: "a", "turbo-frame": "b"} names one attribute twice.
		seen := map[string]bool{}
		pairs(group, func(key string, _ ast.Expr) {
			name := strings.ToLower(strings.ReplaceAll(key, "_", "-"))
			if seen[name] {
				reject("duplicate option %q", key)
			}
			seen[name] = true
			if err := helpers.CheckAttribute(option + "-" + name); err != nil {
				reject("%v", err)
			}
		})
	}
}

func checkEvent(name string) {
	if len(name) > 2 && strings.EqualFold(name[:2], "on") {
		reject("event handler %q: attach it from a script, for example with data: {action: ...}", name)
	}
}

func containsGroup(x ast.Expr) bool {
	found := false
	ast.Inspect(x, func(n ast.Node) bool {
		if lit, ok := n.(*ast.CompositeLit); ok && lit != nil {
			found = true
		}
		return !found
	})
	return found
}

// printGroups restores template spelling for a tree holding named options.
func printGroups(x ast.Expr) string {
	if _, pair := x.(*ast.KeyValueExpr); !pair && !containsGroup(x) {
		return printGo(x)
	}
	switch n := x.(type) {
	case *ast.CallExpr:
		return printGroups(n.Fun) + "(" + printList(n.Args) + ")"
	case *ast.SelectorExpr:
		return printGroups(n.X) + "." + n.Sel.Name
	case *ast.ParenExpr:
		return "(" + printGroups(n.X) + ")"
	case *ast.UnaryExpr:
		return n.Op.String() + printGroups(n.X)
	case *ast.BinaryExpr:
		return printGroups(n.X) + " " + n.Op.String() + " " + printGroups(n.Y)
	case *ast.KeyValueExpr:
		key, _ := strconv.Unquote(n.Key.(*ast.BasicLit).Value)
		if !plainKey(key) {
			key = strconv.Quote(key)
		}
		return key + ": " + printGroups(n.Value)
	case *ast.CompositeLit:
		kind, _ := literalNode(n)
		switch body := printList(n.Elts); kind {
		case dictNode:
			return "{" + body + "}"
		case listNode:
			return "[" + body + "]"
		default:
			return body
		}
	}
	reject("unsupported expression")
	return ""
}

func printList(items []ast.Expr) string {
	parts := make([]string, len(items))
	for i, item := range items {
		parts[i] = printGroups(item)
	}
	return strings.Join(parts, ", ")
}

func plainKey(key string) bool {
	return token.IsIdentifier(key) || token.IsKeyword(key)
}
