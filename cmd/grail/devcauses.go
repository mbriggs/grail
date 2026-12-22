package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/mbriggs/grail/internal/deverror"
)

// reportCause is one error in the chain. Check is Go code that finds it.
type reportCause struct {
	Message string `json:"message,omitempty"`
	Type    string `json:"type"`
	Package string `json:"package,omitempty"` // The type's import path.
	Check   string `json:"check,omitempty"`
	Import  string `json:"check_import,omitempty"` // The package that Check needs besides errors.
	Joined  int    `json:"joined,omitzero"`        // How many errors are directly inside it, if several.
	Branch  int    `json:"branch,omitzero"`        // Which of the joined errors starts here.
	Depth   int    `json:"depth,omitzero"`         // How many joins are around it.
	Cut     bool   `json:"truncated,omitzero"`     // Something inside it isn't listed.

	// From and To place the message in the headline, in UTF-16 units as
	// JavaScript counts. To is 0 if it isn't there.
	From int `json:"-"`
	To   int `json:"-"`
}

// Text is the error's own message, or what stands in for one.
func (c reportCause) Text() string {
	switch {
	case c.Message != "":
		return c.Message
	case c.Joined != 0:
		return fmt.Sprintf("%d errors joined", c.Joined)
	}
	return "no text of its own"
}

// plainErrors name the functions behind the types that they return.
var plainErrors = map[string]string{
	"*errors.errorString": "errors.New or fmt.Errorf",
	"*errors.joinError":   "errors.Join",
	"*fmt.wrapError":      "fmt.Errorf",
	"*fmt.wrapErrors":     "fmt.Errorf",
}

// Made names what created an error, or its type.
func (c reportCause) Made() string {
	if name := plainErrors[c.Type]; name != "" {
		return name
	}
	return c.Type
}

func (c reportCause) String() string {
	text := strings.Repeat("   ", c.Depth)
	if c.Branch != 0 {
		text = strings.Repeat("   ", c.Depth-1) + strconv.Itoa(c.Branch) + ". "
	}
	text += c.Text() + "  (" + c.Made() + ")"
	if c.Check != "" {
		text += "  check with " + c.Check + ", which needs " + c.Import
	}
	if c.Cut {
		text += "  (more inside it isn't listed)"
	}
	return text
}

// causes lists the errors inside another. It returns nothing if the headline
// already says it all.
func (s appSource) causes(d deverror.Detail) []reportCause {
	list := make([]reportCause, 0, len(d.Causes))
	for _, c := range d.Causes {
		check, pkg := s.check(c)
		list = append(list, reportCause{Message: c.Message, Type: c.Type, Package: c.Package, Check: check, Import: pkg, Joined: c.Joined, Branch: c.Branch, Depth: c.Depth, Cut: c.Cut})
	}
	if len(list) == 1 && list[0].Check == "" && !d.MoreCauses {
		return nil
	}
	return list
}

// check returns code that the app could compile and the package it needs, or
// nothing.
func (s appSource) check(c deverror.Cause) (code, pkg string) {
	if c.Name != "" {
		return "errors.Is(err, " + c.Name + ")", c.NamePackage
	}
	// A generic type's name holds import paths, which Go code can't.
	if !deverror.Exported(c.Type) || strings.Contains(c.Type, "[") || !s.imports(c.Package) {
		return "", ""
	}
	return fmt.Sprintf("errors.AsType[%s](err)", c.Type), c.Package
}

// imports reports whether any of the app's packages can import another. That
// leaves out main, and internal packages except those at the app's root.
func (s appSource) imports(pkg string) bool {
	if pkg == "" || pkg == "main" {
		return false
	}
	if own, ok := strings.CutPrefix(pkg, s.module+"/"); ok && s.module != "" {
		if own == "internal" {
			return true
		}
		pkg = strings.TrimPrefix(own, "internal/")
	}
	// Go's own copies of other modules, and external test packages.
	if strings.HasSuffix(pkg, "_test") {
		return false
	}
	return !slices.ContainsFunc(strings.Split(pkg, "/"), func(part string) bool { return part == "internal" || part == "vendor" })
}

// showInHeadline finds the words of the headline that each error added.
func (b *buildStatus) showInHeadline(causes []deverror.Cause) {
	headline := b.Headline()
	start := len(b.Detail) - len(strings.TrimLeftFunc(b.Detail, unicode.IsSpace))
	if len(b.Causes) != len(causes) || !strings.HasPrefix(b.Detail[start:], headline) {
		return
	}
	for i, c := range causes {
		// Both texts come from the app, so check that they agree.
		if c.At < 0 || c.At > len(b.Detail) || c.Message == "" || !strings.HasPrefix(b.Detail[c.At:], c.Message) {
			continue
		}
		from, to := max(c.At-start, 0), min(c.At+len(c.Message)-start, len(headline))
		if from < to {
			b.Causes[i].From, b.Causes[i].To = utf16Len(headline[:from]), utf16Len(headline[:to])
		}
	}
}

func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

// causeLink is one error on a drawn thread. The last one on a thread is an
// innermost error, is cut short, or splits into a thread for each error it
// joins.
type causeLink struct {
	reportCause
	Threads [][]causeLink
	Root    bool
}

// Lanes reports whether the threads fit side by side.
func (l causeLink) Lanes() bool { return l.Depth == 0 && len(l.Threads) < 4 }

// threads turns the flat list into a tree. The list is in reading order, so
// each join is followed by its branches.
func threads(list []reportCause) []causeLink {
	thread, _ := takeThread(list, 0)
	return thread
}

func takeThread(list []reportCause, depth int) (thread []causeLink, rest []reportCause) {
	for i := 0; len(list) != 0 && list[0].Depth == depth && (i == 0 || list[0].Branch == 0); i++ {
		link := causeLink{reportCause: list[0]}
		list = list[1:]
		for len(list) != 0 && list[0].Depth > depth {
			var branch []causeLink
			branch, list = takeThread(list, depth+1)
			link.Threads = append(link.Threads, branch)
		}
		thread = append(thread, link)
	}
	if n := len(thread); n != 0 {
		thread[n-1].Root = len(thread[n-1].Threads) == 0 && !thread[n-1].Cut
	}
	return thread, list
}

// Retold reports whether the drawn chain has every word of the message.
func (b *buildStatus) Retold() bool {
	return len(b.Causes) != 0 && !b.MoreCauses && !slices.ContainsFunc(b.Causes, func(c reportCause) bool { return strings.HasSuffix(c.Message, deverror.Truncated) })
}
