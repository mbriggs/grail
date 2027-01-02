package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/mbriggs/grail/internal/deverror"
)

type routeList struct {
	Routes    []reportRoute `json:"routes"`
	Truncated bool          `json:"routes_truncated,omitzero"`
}

// routes prints the list that the development server shows in the browser.
func (c cli) routes(ctx context.Context, args []string, w io.Writer) error {
	filter, structured, err := routesArgs(args)
	if err != nil {
		return err
	}
	if env := c.getenv("GRAIL_ENV"); env != "" && env != "development" {
		return errors.New("grail routes requires development")
	}
	d, err := c.askRoutes(ctx)
	if err != nil {
		return err
	}
	found := newAppSource(c.dir, c.getenv).listRoutes(d)
	list := routeList{Routes: filterRoutes(found.Routes, filter), Truncated: found.More}
	return list.print(w, os.Stderr, filter, structured)
}

func routesArgs(args []string) (filter []string, structured bool, err error) {
	flags := flag.NewFlagSet("routes", flag.ContinueOnError)
	flags.BoolVar(&structured, "json", false, "print JSON")
	// Accept the flag after a filter too.
	end := len(args)
	if at := slices.Index(args, "--"); at >= 0 {
		end = at
	}
	if at := slices.Index(args[:end], "--json"); at >= 0 {
		args = slices.Concat([]string{"--json"}, args[:at], args[at+1:])
	}
	err = parseFlags(flags, args)
	return flags.Args(), structured, err
}

// print writes the list to w and any remark about it to notes. An empty list
// is an error if there was something to find.
func (l routeList) print(w, notes io.Writer, filter []string, structured bool) error {
	var err error
	if structured {
		err = json.MarshalWrite(w, l, jsontext.AllowInvalidUTF8(true))
		if err == nil {
			_, err = io.WriteString(w, "\n")
		}
	} else {
		err = printRoutes(w, l.Routes)
	}
	remark := ""
	switch {
	case err != nil:
		return err
	case l.Truncated && len(l.Routes) == 0:
		return errors.New("the app has more routes than it could send. The ones it sent have no match")
	case l.Truncated:
		remark = "The app has more routes than it could send.\n"
	case len(l.Routes) == 0 && len(filter) != 0:
		return fmt.Errorf("no route matches %s", strings.Join(filter, " "))
	case len(l.Routes) == 0:
		remark = "The app has no routes.\n"
	}
	_, err = io.WriteString(notes, remark)
	return err
}

func printRoutes(w io.Writer, routes []reportRoute) error {
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, r := range routes {
		source := "-"
		if r.File != "" {
			source = fmt.Sprintf("%s:%d", r.File, r.Line)
		} else if r.SetupFile != "" {
			source = fmt.Sprintf("%s:%d (setup)", r.SetupFile, r.SetupLine)
		}
		if _, err := fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", r.Method, oneLine(r.Path), cmp.Or(r.Handler, "-"), oneLine(source)); err != nil {
			return err
		}
	}
	return table.Flush()
}

var origin = regexp.MustCompile(`(?i)^https?://[^/]*`)

// oneLine escapes the tabs and line breaks that a path can hold.
func oneLine(text string) string {
	if strings.ContainsFunc(text, unicode.IsControl) {
		return strconv.Quote(text)
	}
	return text
}

// filterRoutes keeps the routes that match every word, in the page's order.
func filterRoutes(routes []reportRoute, filter []string) []reportRoute {
	kept := []reportRoute{} // JSON readers expect a list.
	words := strings.Fields(strings.Join(filter, " "))
	for i, word := range words {
		word = origin.ReplaceAllString(word, "")
		if end := strings.IndexAny(word, "?#"); end >= 0 {
			word = word[:end]
		}
		words[i] = cmp.Or(word, "/")
	}
	for _, route := range routes {
		if !slices.ContainsFunc(words, func(word string) bool { return !route.matches(word) }) {
			kept = append(kept, route)
		}
	}
	slices.SortStableFunc(kept, func(a, b reportRoute) int {
		return cmp.Or(cmp.Compare(strings.TrimSuffix(a.Path, "{$}"), strings.TrimSuffix(b.Path, "{$}")), compareMethods(a.Method, b.Method))
	})
	return kept
}

func (r reportRoute) matches(word string) bool {
	// In capitals, POST is the method and doesn't find PostsController.
	switch word {
	case "GET", "HEAD", "POST", "PATCH", "PUT", "DELETE", "OPTIONS", "CONNECT", "TRACE":
		return r.Method == word || r.Method == "Any" || word == "HEAD" && r.Method == "GET"
	}
	// An address finds only the routes that take it. One with a brace is part
	// of a pattern.
	if strings.HasPrefix(word, "/") && !strings.Contains(word, "{") {
		return takesPath(r.Path, word)
	}
	word = strings.ToLower(word)
	for _, text := range []string{r.Method, r.Path, r.Handler, fmt.Sprintf("%s:%d", r.File, r.Line), fmt.Sprintf("%s:%d", r.SetupFile, r.SetupLine)} {
		if strings.Contains(strings.ToLower(text), word) {
			return true
		}
	}
	return false
}

// takesPath reports whether a pattern such as /rooms/{room} takes an address.
func takesPath(pattern, address string) bool {
	_, pattern, _ = strings.Cut(pattern, "/") // Drop a host.
	pattern, exact := strings.CutSuffix(pattern, "{$}")
	have, want := strings.Split(pattern, "/"), strings.Split(strings.TrimPrefix(address, "/"), "/")
	for i, segment := range have {
		last := i == len(have)-1
		if strings.HasSuffix(segment, "...}") || segment == "" && last && !exact {
			return len(want) > i
		}
		if i >= len(want) {
			return false
		}
		sent := plainSegment(want[i])
		prefix, _, wildcard := strings.Cut(segment, "{")
		if wildcard && (len(sent) == len(prefix) || !strings.HasPrefix(sent, prefix)) || !wildcard && sent != plainSegment(segment) {
			return false
		}
	}
	return len(have) == len(want)
}

// askRoutes starts the app on a private address, reads its routes and stops
// it. Only the app knows them, because its own code decides what to register.
func (c cli) askRoutes(ctx context.Context) (d deverror.Detail, result error) {
	tmp, err := os.MkdirTemp("", "grail-routes-")
	if err != nil {
		return d, err
	}
	defer func() { result = errors.Join(result, os.RemoveAll(tmp)) }()
	c.trust = proxyTrust{token: rand.Text()} // No proxy is in front of this app.
	env := make(map[string]string, len(c.env)+3)
	maps.Copy(env, c.env)
	// The request uses a private address, which GRAIL_ALLOWED_HOSTS wouldn't
	// include.
	env["GRAIL_ALLOWED_HOSTS"], env["GRAIL_DEBUG_ERRORS"] = "", ""
	env["GRAIL_ENV"] = "development" // The app refuses to start without one.
	c.env, c.secret = env, c.developmentSecret()
	build, err := c.compileServer(ctx, tmp, "127.0.0.1:0", "", true)
	if err != nil {
		return d, err
	}
	app := build.processes[0]
	// The list goes to stdout. A failure quotes the end of stderr.
	app.Stdin, app.Stdout, app.Stderr = nil, nil, io.Discard
	build.start(func() {})
	addr, exit, err := build.listening(ctx)
	if exit == nil && err == nil {
		if d, err = c.trust.askRoutes(ctx, addr); err != nil {
			// The app may have failed just after it started listening.
			select {
			case stopped := <-build.done:
				exit = &stopped
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
	if exit != nil {
		if exit.err == nil {
			return d, errors.New("the app stopped before it listed its routes")
		}
		return d, errors.New(strings.TrimSpace(escapes.ReplaceAllString(crashText(*exit), "")))
	}
	build.stop()
	stopped := <-build.done // How the app stops doesn't matter, only what it printed.
	if printed := strings.TrimSpace(stopped.output.String()); err != nil && ctx.Err() == nil && printed != "" {
		err = fmt.Errorf("%w\n%s", err, escapes.ReplaceAllString(printed, ""))
	}
	return d, err
}

// listening waits for the app's address. It returns the result of an app that
// stopped instead.
func (b serverBuild) listening(ctx context.Context) (addr string, exit *childExit, err error) {
	ctx, cancel := context.WithTimeout(ctx, startupLimit)
	defer cancel()
	probe := time.NewTicker(25 * time.Millisecond)
	defer probe.Stop()
	for {
		select {
		case stopped := <-b.done:
			return "", &stopped, nil
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return "", nil, fmt.Errorf("the app has not started listening after %s. It may be stuck, or not use web.Serve", startupLimit)
			}
			return "", nil, ctx.Err()
		case <-probe.C:
			if addr, err := os.ReadFile(b.ready); err == nil {
				return string(addr), nil, nil
			}
		}
	}
}

func (t proxyTrust) askRoutes(ctx context.Context, addr string) (d deverror.Detail, result error) {
	ctx, cancel := context.WithTimeout(ctx, startupLimit)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+deverror.RoutesPath, nil)
	if err != nil {
		return d, err
	}
	r.Header.Set(deverror.Token, t.token)
	// Skip any proxy in the environment. The app is on this machine.
	resp, err := (&http.Transport{DisableKeepAlives: true}).RoundTrip(r)
	if err != nil {
		return d, err
	}
	defer func() { result = errors.Join(result, resp.Body.Close()) }()
	d, ok := deverror.Take(resp.Header)
	if !ok || d.Title != "Routes" {
		return d, fmt.Errorf("the app answered %s instead of listing its routes. Pass its mux to web.App.Handler and its environment to web.App.Env", resp.Status)
	}
	if d.NoRoutes {
		return d, errors.New("this Go version keeps its routes in a form Grail can't read")
	}
	return d, nil
}
