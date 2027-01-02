package lint

import (
	"fmt"
	"go/scanner"
	"go/token"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	unusedClass   = "unused-class"
	unsetVariable = "unset-variable"
)

// ownClasses are written by Grail's form rows and by Turbo, outside the application. So are
// all that start with lexxy-.
var ownClasses = []string{"error", "field", "hint", "turbo-progress-bar"}

var (
	cssWord = regexp.MustCompile(`[A-Za-z_-][\w-]*`)
	cssName = regexp.MustCompile(`^[A-Za-z_-][\w-]*`)
	// A script that reads a variable doesn't set it.
	cssVariable = regexp.MustCompile("(?:(var|getPropertyValue)\\(\\s*[\"'`]?)?(--[\\w-]+)")
	attribute   = regexp.MustCompile(`^[\w:.@-]+`)
)

// otherAttributes hold words that are no classes, such as role="search".
var otherAttributes = []string{"action", "for", "href", "id", "method", "name", "role", "src", "type"}

// StyleProblem is a part of a stylesheet that has no effect.
type StyleProblem struct {
	Message      string
	Line, Column int
}

// Styles compares an application's stylesheets with the files that could use them. Add all of
// them before the first call to Check. A word in the right place counts as a class, so this
// misses some unused classes.
type Styles struct {
	classes, variables map[string]bool
}

// Add notes the classes that a template, script or Go file mentions, and the variables that it
// or a stylesheet sets.
func (s *Styles) Add(name string, data []byte) {
	if s.classes == nil {
		s.classes, s.variables = map[string]bool{}, map[string]bool{}
		for _, class := range ownClasses {
			s.classes[class] = true
		}
	}
	src := string(data)
	ext := path.Ext(name)
	if ext == ".css" {
		p := sheet{src: src, set: func(variable string) { s.variables[variable] = true }, class: s.addLexxy(path.Base(name))}
		p.walk()
		return
	}
	for _, match := range cssVariable.FindAllStringSubmatch(src, -1) {
		if match[1] == "" {
			s.variables[match[2]] = true
		}
	}
	switch {
	case strings.HasSuffix(name, ".gen.go") || strings.HasSuffix(name, ".min.js"):
		// A bundled highlighter mentions every common word.
	case ext == ".go":
		s.addGo(data)
	case ext == ".js" || ext == ".mjs":
		s.addStrings(src, false)
	default:
		s.addTemplate(src)
	}
}

// addLexxy notes the classes that the editor gives to its elements, such as node--selected. Its
// script is minified, but its stylesheets name them. The one for content also has common
// words, such as comment, for the colors of code. Those could hide an application's own.
func (s *Styles) addLexxy(sheet string) func(string, int) {
	return func(class string, _ int) {
		if sheet == "lexxy-editor.css" || sheet == "lexxy-content.css" && strings.ContainsAny(class, "-_") {
			s.classes[class] = true
		}
	}
}

func (s *Styles) addText(text string) {
	for _, word := range cssWord.FindAllString(text, -1) {
		s.classes[word] = true
	}
	// A class such as sm:flex is no ordinary word.
	for word := range strings.FieldsFuncSeq(text, func(r rune) bool { return strings.ContainsRune(" \t\r\n\"'`<>=", r) }) {
		s.classes[word] = true
	}
}

func (s *Styles) addGo(data []byte) {
	files := token.NewFileSet()
	var scan scanner.Scanner
	scan.Init(files.AddFile("", files.Base(), len(data)), data, func(token.Position, string) {}, 0)
	//grail:loop input
	for {
		_, kind, text := scan.Scan()
		if kind == token.EOF {
			return
		}
		if kind != token.STRING {
			continue
		}
		if value, err := strconv.Unquote(text); err == nil {
			s.addText(value)
		}
	}
}

// addStrings reads the quoted text of a script, or of an expression in a template. There, a
// name before a colon is a class too, as in {active: data.Current}.
func (s *Styles) addStrings(src string, keys bool) {
	for i := 0; i < len(src); {
		switch rest := src[i:]; {
		case strings.HasPrefix(rest, "//"):
			i += until(rest, "\n")
		case strings.HasPrefix(rest, "/*"):
			i += until(rest, "*/")
		case strings.ContainsRune("\"'`", rune(rest[0])):
			n := quoted(rest)
			s.addText(rest[1:max(1, n-1)])
			i += n
		case keys && isName(rest[0]):
			name := cssName.FindString(rest)
			if strings.HasPrefix(rest[len(name):], ":") {
				s.classes[name] = true
			}
			i += max(1, len(name))
		default:
			i++
		}
	}
}

// addTemplate reads the attributes of each tag and the strings of each expression. Text and
// the names of tags and attributes are no classes.
func (s *Styles) addTemplate(src string) {
	for i := 0; i < len(src); {
		switch rest := src[i:]; {
		case strings.HasPrefix(rest, "<!--"):
			i += until(rest, "-->")
		case strings.HasPrefix(rest, "{{"), strings.HasPrefix(rest, "{%"):
			i += s.addExpression(rest)
		case len(rest) > 1 && rest[0] == '<' && isName(rest[1]):
			i += s.addTag(rest)
		default:
			i++
		}
	}
}

func (s *Styles) addExpression(src string) int {
	end := "}}"
	if src[1] == '%' {
		end = "%}"
	}
	for i := 2; i < len(src); {
		if strings.HasPrefix(src[i:], end) {
			s.addStrings(src[2:i], true)
			return i + 2
		}
		if strings.ContainsRune("\"'`", rune(src[i])) {
			i += quoted(src[i:])
		} else {
			i++
		}
	}
	return len(src)
}

func (s *Styles) addTag(src string) int {
	i := 1 + len(attribute.FindString(src[1:]))
	name := ""
	for i < len(src) {
		rest := src[i:]
		switch {
		case rest[0] == '>':
			return i + 1
		case strings.HasPrefix(rest, "{{"), strings.HasPrefix(rest, "{%"):
			i += s.addExpression(rest)
		case rest[0] == '"' || rest[0] == '\'':
			i += s.addValue(rest, slices.Contains(otherAttributes, name))
			name = ""
		case rest[0] == '=':
			i++
			if i < len(src) && isName(src[i]) {
				n := strings.IndexAny(src[i:], " \t\r\n>{")
				if n < 0 {
					n = len(src) - i
				}
				if !slices.Contains(otherAttributes, name) {
					s.addText(src[i : i+n])
				}
				i += n
			}
		default:
			if word := attribute.FindString(rest); word != "" {
				name = strings.ToLower(word)
				i += len(word)
			} else {
				i++
			}
		}
	}
	return i
}

// addValue reads a quoted attribute, whose expressions can have quotes of their own.
func (s *Styles) addValue(src string, skip bool) int {
	start := 1
	text := func(end int) {
		if !skip {
			s.addText(src[start:end])
		}
	}
	for i := 1; i < len(src); {
		switch rest := src[i:]; {
		case rest[0] == src[0]:
			text(i)
			return i + 1
		case strings.HasPrefix(rest, "{{"), strings.HasPrefix(rest, "{%"):
			text(i)
			i += s.addExpression(rest)
			start = i
		default:
			i++
		}
	}
	return len(src)
}

// Check reports the classes that nothing mentions and the variables that nothing sets.
func (s *Styles) Check(data []byte) []StyleProblem {
	src := string(data)
	var problems []StyleProblem
	report := func(rule, text string, at int) {
		before := src[:at]
		line := strings.LastIndexByte(before, '\n') + 1
		problems = append(problems, StyleProblem{
			Message: "[" + rule + "] " + text,
			Line:    1 + strings.Count(before, "\n"), Column: 1 + utf8.RuneCountInString(before[line:]),
		})
	}
	p := sheet{
		src: src,
		class: func(class string, at int) {
			// Code can number them, as in "step-" + n.
			if !s.classes[class] && !s.classes[strings.TrimRight(class, "0123456789")] && !strings.HasPrefix(class, "lexxy-") {
				report(unusedClass, fmt.Sprintf("no template, script or Go file mentions the class %q", class), at)
			}
		},
		read: func(variable string, at int) {
			if !s.variables[variable] {
				report(unsetVariable, fmt.Sprintf("nothing sets %s, so the browser drops this declaration; set it or add a fallback", variable), at)
			}
		},
	}
	p.walk()
	return problems
}

// sheet walks a stylesheet. It knows comments, strings and blocks, and leaves the rest of the
// grammar to the browser.
type sheet struct {
	set         func(string)
	class, read func(string, int)
	src         string
	file        []string // The rules that the whole file ignores.
	pos         int
}

func (p *sheet) walk() {
	for p.pos < len(p.src) {
		p.block("", nil) // It returns early at a brace too many, where a browser goes on.
	}
}

// block reads rules and declarations up to the closing brace.
func (p *sheet) block(parent string, ignored []string) {
	var next []string
	for p.pos < len(p.src) {
		rest := p.src[p.pos:]
		switch {
		case strings.ContainsRune(" \t\r\n\f;", rune(rest[0])):
			p.pos++
		case strings.HasPrefix(rest, "/*"):
			n := until(rest, "*/")
			next = append(next, p.directive(rest[2:n])...)
			p.pos += n
		case rest[0] == '}':
			p.pos++
			return
		default:
			p.item(parent, slices.Concat(ignored, next))
			next = nil
		}
	}
}

// directive reads grail:ignore for the next item and grail:ignore-file for the sheet.
func (p *sheet) directive(comment string) []string {
	words := strings.Fields(strings.TrimSuffix(comment, "*/"))
	if len(words) < 2 || words[1] != unusedClass && words[1] != unsetVariable {
		return nil
	}
	switch words[0] {
	case "grail:ignore":
		return words[1:2]
	case "grail:ignore-file":
		p.file = append(p.file, words[1])
	}
	return nil
}

func (p *sheet) item(parent string, ignored []string) {
	start := p.pos
	end := start + itemEnd(p.src[start:])
	p.pos = end
	text := p.src[start:end]
	skip := func(rule string) bool { return slices.Contains(ignored, rule) || slices.Contains(p.file, rule) }
	if end == len(p.src) || p.src[end] != '{' {
		if p.set != nil && strings.HasPrefix(text, "--") {
			p.set(cssName.FindString(text))
		}
		if p.read != nil && !skip(unsetVariable) {
			p.variables(text, start)
		}
		return
	}
	p.pos++
	at := ""
	if name, ok := strings.CutPrefix(text, "@"); ok {
		at = strings.ToLower("@" + cssName.FindString(name))
	}
	if p.set != nil && at == "@property" {
		p.set(cssName.FindString(strings.TrimSpace(text[len(at):])))
	}
	// The steps of an animation, such as 12.5%, aren't selectors.
	if p.class != nil && (at == "" || at == "@scope") && !strings.HasSuffix(parent, "keyframes") && !skip(unusedClass) {
		p.selector(text, start)
	}
	p.block(at, ignored)
}

func (p *sheet) variables(text string, start int) {
	for i := 0; i < len(text); {
		rest := text[i:]
		switch {
		case strings.HasPrefix(rest, "/*"):
			i += until(rest, "*/")
		case rest[0] == '"' || rest[0] == '\'':
			i += quoted(rest)
		case len(rest) > 4 && strings.EqualFold(rest[:4], "var(") && (i == 0 || !isName(text[i-1])):
			i += 4
			i += len(text[i:]) - len(strings.TrimLeft(text[i:], " \t\r\n"))
			name := cssName.FindString(text[i:])
			if after := strings.TrimLeft(text[i+len(name):], " \t\r\n"); strings.HasPrefix(name, "--") && strings.HasPrefix(after, ")") {
				p.read(name, start+i)
			}
			i += len(name)
		default:
			i++
		}
	}
}

func (p *sheet) selector(text string, start int) {
	for i := 0; i < len(text); {
		rest := text[i:]
		switch {
		case strings.HasPrefix(rest, "/*"):
			i += until(rest, "*/")
		case rest[0] == '"' || rest[0] == '\'':
			i += quoted(rest)
		case rest[0] == '[':
			i += bracket(rest)
		case rest[0] == '\\':
			i += min(2, len(rest))
		case rest[0] == '.':
			name, n := identifier(rest[1:])
			if name != "" {
				p.class(name, start+i)
			}
			i += 1 + n
		default:
			i++
		}
	}
}

// itemEnd finds the brace or semicolon after a selector, at-rule or declaration.
func itemEnd(src string) int {
	depth := 0
	for i := 0; i < len(src); {
		rest := src[i:]
		switch c := rest[0]; {
		case strings.HasPrefix(rest, "/*"):
			i += until(rest, "*/")
			continue
		case c == '"' || c == '\'':
			i += quoted(rest)
			continue
		case c == '\\':
			i++
		case len(rest) > 4 && strings.EqualFold(rest[:4], "url("):
			// An address can have any character, such as the semicolon in a data URL.
			if after := strings.TrimLeft(rest[4:], " \t\r\n"); after == "" || after[0] != '"' && after[0] != '\'' {
				i += until(rest, ")")
				continue
			}
		case c == '(' || c == '[':
			depth++
		case c == ')' || c == ']':
			depth--
		case depth <= 0 && (c == ';' || c == '{' || c == '}'):
			return i
		}
		i++
	}
	return len(src)
}

// bracket returns the length of an attribute selector, whose value can hold a dot.
func bracket(src string) int {
	for i := 1; i < len(src); {
		switch src[i] {
		case ']':
			return i + 1
		case '"', '\'':
			i += quoted(src[i:])
		default:
			i++
		}
	}
	return len(src)
}

// identifier reads a class name and its length in the source, where sm\:flex means sm:flex.
func identifier(src string) (string, int) {
	var name strings.Builder
	i := 0
	for i < len(src) {
		c := src[i]
		switch {
		case isName(c) || c == '-' || c >= '0' && c <= '9' && i > 0:
			name.WriteByte(c)
			i++
		case c == '\\' && i+1 < len(src):
			hex := 0
			for hex < 6 && i+1+hex < len(src) && strings.IndexByte("0123456789abcdefABCDEF", src[i+1+hex]) >= 0 {
				hex++
			}
			if hex == 0 {
				_, size := utf8.DecodeRuneInString(src[i+1:])
				name.WriteString(src[i+1 : i+1+size])
				i += 1 + size
				continue
			}
			code, err := strconv.ParseInt(src[i+1:i+1+hex], 16, 32)
			if err != nil {
				return "", len(src)
			}
			name.WriteRune(rune(code))
			i += 1 + hex
			if i < len(src) && src[i] == ' ' {
				i++
			}
		default:
			return name.String(), i
		}
	}
	return name.String(), i
}

func isName(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= utf8.RuneSelf
}

// until returns the length of src through the first end, or all of it.
func until(src, end string) int {
	if i := strings.Index(src, end); i >= 0 {
		return i + len(end)
	}
	return len(src)
}

// quoted returns the length of the string at the start of src. Only a template literal can
// span lines, so an apostrophe in a regular expression costs no more than its line.
func quoted(src string) int {
	for i := 1; i < len(src); i++ {
		switch src[i] {
		case src[0]:
			return i + 1
		case '\\':
			i++
		case '\n':
			if src[0] != '`' {
				return i
			}
		}
	}
	return len(src)
}
