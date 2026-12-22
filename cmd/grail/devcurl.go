package main

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"
)

const truncatedText = " [truncated]"

// curl writes a command for a POSIX shell that repeats the request, with
// private values left as placeholders. Without the whole body the command
// would send something else, so there is none.
func (r *requestInfo) curl(address, media string, complete bool) string {
	cut := func(f field) bool { return f.Truncated }
	if !complete || slices.ContainsFunc(r.Parameters, cut) || slices.ContainsFunc(r.Headers, cut) {
		return ""
	}
	command := []string{"curl " + shellQuote(address)}
	if strings.ContainsAny(address, "[]{}") {
		command[0] = "curl --globoff " + shellQuote(address)
	}
	form, sent := formOptions(r.Parameters, media == "multipart/form-data")
	headers, legal := headerOptions(r.Headers, len(form) != 0)
	if !sent || !legal {
		return ""
	}
	if len(form) != 0 || r.Method != http.MethodGet {
		command = append(command, "-X "+shellQuote(r.Method))
	}
	command = append(command, headers...)
	if len(r.Cookies) != 0 {
		cookies := make([]string, 0, len(r.Cookies))
		for _, c := range r.Cookies {
			cookies = append(cookies, c.Name+"="+c.Value)
		}
		command = append(command, "-b "+shellQuote(strings.Join(cookies, "; ")))
	}
	return strings.Join(append(command, form...), " \\\n  ")
}

// headerOptions reports false for a header that cannot be pasted.
func headerOptions(headers []field, form bool) ([]string, bool) {
	var options []string
	for _, h := range headers {
		// curl writes the type of the form it sends.
		if connectionHeader(h.Name) || form && h.Name == "Content-Type" {
			continue
		}
		value := h.Name + ": " + h.Value
		if h.Value == "" {
			value = h.Name + ";" // How curl spells an empty header.
		}
		if strings.ContainsFunc(value, unicode.IsControl) {
			return nil, false
		}
		options = append(options, "-H "+shellQuote(value))
	}
	return options, true
}

// formOptions reports false for a form that curl cannot send.
func formOptions(parameters []field, multipart bool) ([]string, bool) {
	var options []string
	for _, p := range parameters {
		if p.From != "form" && p.From != "file" {
			continue
		}
		option, ok := formOption(p, multipart)
		if !ok {
			return nil, false
		}
		options = append(options, option)
	}
	return options, !multipart || len(options) != 0 // It cannot send an empty multipart form.
}

func formOption(p field, multipart bool) (string, bool) {
	control := strings.ContainsFunc(p.Name+p.Value, unicode.IsControl)
	switch {
	case !multipart && (control || p.Name == ""): // curl drops a leading "=".
		return "--data-raw " + shellQuote(url.QueryEscape(p.Name)+"="+url.QueryEscape(p.Value)), true
	case !multipart:
		name := strings.NewReplacer("%5B", "[", "%5D", "]").Replace(url.QueryEscape(p.Name))
		return "--data-urlencode " + shellQuote(name+"="+p.Value), true
	case control || strings.Contains(p.Name, "=") || p.From == "file" && p.Value == "-":
		// curl cannot escape these in a multipart form, and reads "-" from the terminal.
		return "", false
	case p.From == "file":
		return "-F " + shellQuote(p.Name+`=@"`+strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(p.Value)+`"`+partType(p.Media)), true
	}
	return "--form-string " + shellQuote(p.Name+"="+p.Value), true
}

// shellQuote makes one shell word. Pasting a control character can end the line
// even inside quotes, so none gets through.
func shellQuote(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return unicode.ReplacementChar
		}
		return r
	}, s)
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func partType(media string) string {
	if media == "" {
		return ""
	}
	return ";type=" + media
}

// connectionHeader reports headers that curl sets itself or that describe
// the browser's connection. Accept-Encoding would print compressed bytes.
// The app may act on any other, including Origin and User-Agent.
func connectionHeader(name string) bool {
	return strings.HasPrefix(name, "Sec-Ch-") || slices.Contains([]string{
		"Accept-Encoding", "Connection", "Content-Length", "Host", "Priority", "Upgrade-Insecure-Requests",
	}, name)
}

// Text is the whole request section to paste into an issue.
func (r *requestInfo) Text() string {
	var out strings.Builder
	fmt.Fprintf(&out, "%s %s\nStatus: %d\n", r.Method, r.Path, r.Status)
	for _, g := range []fieldGroup{{"Parameters", r.Parameters}, {"Request headers", r.Headers}, {"Cookies", r.Cookies}, {"Response headers", r.Answer}} {
		if len(g.Fields) != 0 {
			fmt.Fprintf(&out, "\n%s\n%s\n", g.Name, g.Text())
		}
	}
	if r.Note != "" {
		fmt.Fprintf(&out, "\n%s\n", r.Note)
	}
	return out.String()
}

// Text lists the fields one to a line.
func (g fieldGroup) Text() string {
	lines := make([]string, 0, len(g.Fields))
	for _, f := range g.Fields {
		line := f.Name + ": " + f.Value
		if f.From != "" {
			line = f.Name + " (" + f.From + "): " + f.Value
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}
