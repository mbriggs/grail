package main

import (
	"bytes"
	"cmp"
	"fmt"
	"html/template"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	excerptContext = 5
	maxIssues      = 10
	maxSource      = 1 << 20
)

// appSource finds the application's own files in compiler output, template
// errors and stack traces. The zero value finds nothing.
type appSource struct {
	dir, module, editor     string
	goVersion, grailVersion string
	grailReplaced           bool
	real                    string // dir without symbolic links, as compilers may report it.
}

func newAppSource(dir string, getenv func(string) string) appSource {
	s := appSource{editor: editorPattern(cmp.Or(getenv("GRAIL_EDITOR"), getenv("VISUAL"), getenv("EDITOR")))}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return s
	}
	s.dir, s.real = abs, abs
	if resolved, linkErr := filepath.EvalSymlinks(abs); linkErr == nil {
		s.real = resolved
	}
	// #nosec G304 -- The developer chose this application directory.
	data, err := os.ReadFile(filepath.Join(abs, "go.mod"))
	if err == nil {
		s.readModule(string(data))
	}
	return s
}

// readModule takes the names and versions the page needs from go.mod.
func (s *appSource) readModule(text string) {
	for line := range strings.Lines(text) {
		line, _, _ = strings.Cut(line, "//")
		if name, ok := strings.CutPrefix(line, "module "); ok {
			s.module = strings.Trim(strings.TrimSpace(name), `"`)
		}
		f := strings.Fields(line)
		if len(f) > 1 && (f[0] == "require" || f[0] == "replace") {
			f = f[1:]
		}
		switch {
		case len(f) == 2 && f[0] == "go":
			s.goVersion = f[1]
		case len(f) < 2 || f[0] != frameworkModule:
		case slices.Contains(f, "=>"):
			s.grailVersion, s.grailReplaced = "", true
		case !s.grailReplaced:
			s.grailVersion = f[1]
		}
	}
}

var editorScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)

var editorPatterns = map[string]string{
	"code":     "vscode://file{path}:{line}",
	"cursor":   "cursor://file{path}:{line}",
	"goland":   "goland://open?file={path}&line={line}",
	"idea":     "idea://open?file={path}&line={line}",
	"mate":     "txmt://open?url=file://{path}&line={line}",
	"mvim":     "mvim://open?url=file://{path}&line={line}",
	"subl":     "subl://open?url=file://{path}&line={line}",
	"windsurf": "windsurf://file{path}:{line}",
	"zed":      "zed://file{path}:{line}",
}

// Terminal editors have no URL a browser can open. GRAIL_EDITOR also accepts
// a pattern containing {path} and {line}.
func editorPattern(name string) string {
	if !strings.Contains(name, "{path}") {
		command, _, _ := strings.Cut(name, " ")
		return editorPatterns[filepath.Base(command)]
	}
	switch strings.ToLower(editorScheme.FindString(name)) {
	case "", "javascript://", "data://", "vbscript://":
		return ""
	}
	return name
}

type sourceLine struct {
	Before, Mark, After []piece
	Number              int
	Active              bool
}

type excerpt struct {
	Path  string
	Link  template.URL
	Lines []sourceLine
	Line  int
	// Column counts bytes from 1. It is 0 when unknown.
	Column int
}

// open finds a reported file inside the application. Builds with -trimpath
// report the module path in place of the directory. Template errors are
// relative to web/views. Error text can name any file, so open only regular
// source files that stay inside the directory.
func (s appSource) open(name string) (*os.File, string) {
	if ext := path.Ext(name); s.dir == "" || ext != ".go" && ext != ".grail" {
		return nil, ""
	}
	name = filepath.ToSlash(name)
	for _, prefix := range []string{filepath.ToSlash(s.dir), filepath.ToSlash(s.real), s.module} {
		if rel, ok := strings.CutPrefix(name, prefix+"/"); ok && prefix != "" {
			name = rel
			break
		}
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, ""
	}
	defer func() { _ = root.Close() }()
	for _, candidate := range []string{path.Clean(name), path.Join("web/views", name)} {
		if info, err := root.Stat(candidate); err != nil || !info.Mode().IsRegular() {
			continue
		}
		if f, err := root.Open(candidate); err == nil {
			return f, candidate
		}
	}
	return nil, ""
}

func (s appSource) excerpt(name string, line, column int) *excerpt {
	return s.excerptAround(name, line, column, excerptContext)
}

func (s appSource) excerptAround(name string, line, column, context int) *excerpt {
	if line < 1 {
		return nil
	}
	f, rel := s.open(name)
	if f == nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	e := &excerpt{Path: rel, Line: line, Link: s.link(rel, line)}
	// A comment or string can start well before the excerpt, so read it all.
	data, err := io.ReadAll(io.LimitReader(f, maxSource))
	if err != nil {
		return nil
	}
	text := highlight(rel, string(data))
	at := 0
	for n := 1; n <= line+context && at < len(data); n++ {
		start, end := at, len(data)
		if i := bytes.IndexByte(data[at:], '\n'); i >= 0 {
			end = at + i
		}
		at = end + 1
		if n < line-context {
			continue
		}
		if end > start && data[end-1] == '\r' {
			end--
		}
		row := sourceLine{Number: n, Active: n == line}
		from, to := end, end
		if row.Active {
			content := string(data[start:end])
			if path.Ext(rel) == ".grail" {
				column = byteColumn(content, column)
			}
			e.Column = column
			from, to = mark(content, column)
			from, to = start+from, start+to
		}
		row.Before, row.Mark, row.After = text.pieces(start, from), text.pieces(from, to), text.pieces(to, end)
		e.Lines = append(e.Lines, row)
	}
	if len(e.Lines) == 0 || e.Lines[len(e.Lines)-1].Number < line {
		return nil // The file is shorter than reported.
	}
	return e
}

func (l sourceLine) text() string {
	var out strings.Builder
	for _, p := range slices.Concat(l.Before, l.Mark, l.After) {
		out.WriteString(p.Text)
	}
	return out.String()
}

// byteColumn converts a template error's column, which counts characters.
// The Go compiler counts bytes.
func byteColumn(text string, column int) int {
	for at := range text {
		if column--; column == 0 {
			return at + 1
		}
	}
	return 0
}

// mark finds the name, string, tag or symbol at a byte column.
func mark(text string, column int) (start, stop int) {
	at := column - 1
	if at < 0 || at >= len(text) || !utf8.RuneStart(text[at]) {
		return len(text), len(text)
	}
	rest := text[at:]
	first, size := utf8.DecodeRuneInString(rest)
	end := size
	switch {
	case strings.HasPrefix(rest, "{{") || strings.HasPrefix(rest, "{%"):
		end = len(rest)
		if n := closing(rest[2:], map[byte]string{'{': "}}", '%': "%}"}[rest[1]]); n >= 0 {
			end = n + 4
		}
	case first == '"' || first == '`':
		if quoted, err := strconv.QuotedPrefix(rest); err == nil {
			end = len(quoted)
		}
	case first == '_' || unicode.IsLetter(first):
		end = strings.IndexFunc(rest, func(r rune) bool {
			return r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r)
		})
		if end < 0 {
			end = len(rest)
		}
	}
	return at, at + end
}

func (s appSource) link(rel string, line int) template.URL {
	if s.editor == "" {
		return ""
	}
	full := filepath.ToSlash(filepath.Join(s.dir, rel))
	if !strings.HasPrefix(full, "/") {
		full = "/" + full // A Windows drive.
	}
	// The pattern may put the path in a query, where & and + have meaning.
	escaped := strings.NewReplacer("+", "%20", "%2F", "/").Replace(url.QueryEscape(full))
	// #nosec G203 -- The developer sets the pattern, and the path is escaped.
	return template.URL(strings.NewReplacer("{path}", escaped, "{line}", strconv.Itoa(line)).Replace(s.editor))
}

type issue struct {
	Source  *excerpt
	Message string
}

var located = regexp.MustCompile(`^(.+?\.(?:go|grail)):(\d+)(?::(\d+))?:?\s*(.*)$`)

// issues reads the located errors from compiler or template output. Indented
// lines continue the previous error. It reports whether there are more.
func (s appSource) issues(text string) (found []issue, more bool) {
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(line, "\t") && len(found) != 0 {
			found[len(found)-1].Message += "\n" + strings.TrimSpace(line)
			continue
		}
		m := located.FindStringSubmatch(line)
		if m == nil || strings.HasSuffix(line, ": too many errors") {
			more = more || m != nil
			continue
		}
		if len(found) == maxIssues {
			return found, true
		}
		number, _ := strconv.Atoi(m[2])
		column, _ := strconv.Atoi(m[3])
		name, before := m[1], ""
		source := s.excerpt(name, number, column)
		if at := strings.LastIndex(name, ": "); source == nil && at >= 0 {
			before, name = name[:at+2], name[at+2:]
			source = s.excerpt(name, number, column)
		}
		if source != nil {
			found = append(found, issue{Message: strings.TrimSpace(before + m[4]), Source: source})
		}
	}
	return found, more
}

type frame struct {
	Source *excerpt // Set for the application's own code.
	Func   string
	Where  string
	File   string // File and Line are the parts of Where.
	Line   int
	App    bool // The app's own code, even when its source has moved.
}

// frames reads a trace from debug.Stack, leaving out the recovery that
// printed it.
func (s appSource) frames(stack string) []frame {
	var all []frame
	lines := strings.Split(stack, "\n")
	for i := 0; i+1 < len(lines); i++ {
		location, ok := strings.CutPrefix(lines[i+1], "\t")
		if !ok {
			continue
		}
		name := strings.TrimPrefix(lines[i], "created by ")
		name, _, _ = strings.Cut(name, " in goroutine ")
		if at := strings.LastIndex(name, "("); at > 0 && strings.HasSuffix(name, ")") {
			name = name[:at]
		}
		i++
		if name == "panic" {
			all = nil
			continue
		}
		location, _, _ = strings.Cut(location, " +0x")
		f := frame{Func: name[strings.LastIndex(name, "/")+1:], Where: location, App: s.module != "" && strings.HasPrefix(location, s.module+"/")}
		f.File = location
		if at := strings.LastIndex(location, ":"); at > 0 {
			f.File = location[:at]
			f.Line, _ = strconv.Atoi(location[at+1:])
			f.Source = s.excerpt(f.File, f.Line, 0)
		}
		if f.Source != nil {
			f.App, f.File = true, f.Source.Path
			f.Where = fmt.Sprintf("%s:%d", f.Source.Path, f.Source.Line)
		}
		all = append(all, f)
	}
	return all
}

// function finds one of the app's functions by name. Its frame is where the
// function starts.
func (s appSource) function(name string) *frame {
	h := handlers{source: s, packages: map[string]map[string]place{}}.find(name)
	source := s.excerpt(h.File, h.Line, 0)
	if source == nil {
		return nil
	}
	return &frame{Func: h.Name, Where: fmt.Sprintf("%s:%d", source.Path, source.Line), File: source.Path, Line: source.Line, App: true, Source: source}
}

// explain finds the source behind a failure.
func (s appSource) explain(b *buildStatus) {
	// Other messages may quote a visitor's input, so a file they name says
	// nothing about where the error came from.
	if b.Title == "Build failed" || b.Title == "Template error" {
		b.Issues, b.More = s.issues(b.Detail)
	}
	for _, f := range s.frames(b.Stack) {
		b.Frames = append(b.Frames, f)
		if f.Source != nil {
			b.AppFrames = append(b.AppFrames, f)
		}
	}
	if b.Returned != nil {
		b.Frames, b.AppFrames = []frame{*b.Returned}, []frame{*b.Returned}
	}
	if len(b.Issues) == 0 && len(b.AppFrames) != 0 {
		message := b.Detail
		if b.Unlocated() {
			message = b.Headline() // The chain below has the rest.
		}
		b.Issues = []issue{{Message: message, Source: b.AppFrames[0].Source}}
	}
	r := s.report(b)
	b.Markdown, b.JSON = r.markdown(), r.json()
}

// sources lists each place in the app that the failure names, once.
func (b *buildStatus) sources() []*excerpt {
	sources := make([]*excerpt, 0, len(b.Issues)+len(b.AppFrames))
	for _, i := range b.Issues {
		sources = append(sources, i.Source)
	}
	for _, f := range b.AppFrames {
		// A recursive function appears in the trace many times.
		if !slices.ContainsFunc(sources, func(e *excerpt) bool { return e.Path == f.Source.Path && e.Line == f.Source.Line }) {
			sources = append(sources, f.Source)
		}
	}
	return sources
}
