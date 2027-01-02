package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func liveApp(t *testing.T, args ...[]string) (cli, func(string) string, func() error) {
	t.Helper()
	app, root := javascriptApp(t)
	for _, command := range args {
		if err := app.run(t.Context(), command); err != nil {
			t.Fatal(err)
		}
	}
	return app, func(path string) string { return javascriptFile(t, root, path) },
		func() error { return app.run(t.Context(), []string{"g", "live", "--sqlite"}) }
}

// testApp runs the generated app's own tests after an edit.
func testApp(t *testing.T, app cli) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", "test", "-vet=all", "./...")
	cmd.Dir = app.dir
	cmd.Env = append(cmd.Environ(), "GRAIL_ENV=", "SECRET_KEY_BASE=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestLiveGeneration(t *testing.T) {
	t.Parallel()
	for name, commands := range map[string][][]string{
		"guest":     nil,
		"signed in": {{"g", "authentication", "--sqlite"}, {"db:prepare", "--sqlite", "shop.sqlite3"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			app, read, live := liveApp(t, commands...)
			if err := live(); err != nil {
				t.Fatal(err)
			}
			secrets := map[string]string{"web/streams/secrets_test.go": streamSecrets}
			if name == "signed in" {
				secrets["web/controllers/secrets_test.go"] = signInSecrets
			}
			for path, source := range secrets {
				if err := os.WriteFile(filepath.Join(app.dir, path), []byte(source), 0600); err != nil {
					t.Fatal(err)
				}
			}
			testApp(t, app)
			paths := []string{streamsSource, applicationController, routesPath, layoutPath}
			var before []string
			for _, path := range paths {
				before = append(before, read(path))
			}
			if strings.Contains(before[0], "Resume(") != (name == "signed in") {
				t.Fatal(before[0])
			}
			if strings.Count(before[2], `public.Handle("GET /cable", app.Streams)`) != 1 || strings.Count(before[3], "\t"+csrfTag+"\n\t"+importmapTag+"\n") != 1 {
				t.Fatal(before[2], before[3])
			}
			if err := live(); err != nil {
				t.Fatal(err)
			}
			for i, path := range paths {
				if read(path) != before[i] {
					t.Errorf("a second run changed %s", path)
				}
			}
		})
	}
}

func TestLiveDatabase(t *testing.T) {
	t.Parallel()
	app, read, _ := liveApp(t)
	before := read(routesPath)
	if err := app.run(t.Context(), []string{"g", "live"}); err == nil || !strings.Contains(err.Error(), "--sqlite") {
		t.Fatal("installed PostgreSQL migrations in a SQLite app", err)
	}
	if read(routesPath) != before {
		t.Fatal("changed the routes")
	}
}

// A customized file stops every edit. The others would not compile alone.
func TestLiveCustomizedApp(t *testing.T) {
	t.Parallel()
	for path, edit := range map[string][2]string{
		applicationController: {"DB ", "Streams []string\n\tDB "},
		routesPath:            {"app := application(db)", "app := application(db)\n\tmux.HandleFunc(\"GET /cable\", nil)"},
		"web/routes.go#order": {"\tforms, err := registerResources(mux, app)\n\tif err != nil {\n\t\treturn nil, err\n\t}\n", ""},
		layoutPath:            {importmapTag, "<!-- " + importmapTag + " -->{{ ImportmapTags(\"application\") }}"},
	} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			path, _, _ = strings.Cut(path, "#")
			app, root := javascriptApp(t)
			if err := app.javascript(nil); err != nil {
				t.Fatal(err)
			}
			source := javascriptFile(t, root, path)
			changed := strings.Replace(source, edit[0], edit[1], 1)
			if changed == source {
				t.Fatal("nothing to edit in", source)
			}
			if err := root.WriteFile(path, []byte(changed), 0600); err != nil {
				t.Fatal(err)
			}
			if err := app.run(t.Context(), []string{"g", "live", "--sqlite"}); err != nil {
				t.Fatal(err)
			}
			if got := javascriptFile(t, root, path); got != changed {
				t.Fatal(got)
			}
			if strings.Contains(javascriptFile(t, root, routesPath), "streams.New(") || strings.Contains(javascriptFile(t, root, applicationController), "*streams.Streams\n") {
				t.Fatal("wired part of the app")
			}
		})
	}
}

// A comment that mentions the call is not the call, and a package with other
// contents stays as it is.
func TestLiveExistingNames(t *testing.T) {
	t.Parallel()
	app, root := javascriptApp(t)
	routes := javascriptFile(t, root, routesPath) + "\n// TODO: streams.New(db) on /cables\n"
	if err := root.WriteFile(routesPath, []byte(routes), 0600); err != nil {
		t.Fatal(err)
	}
	if err := app.run(t.Context(), []string{"g", "live", "--sqlite"}); err != nil {
		t.Fatal(err)
	}
	if got := javascriptFile(t, root, routesPath); strings.Count(got, "app.Streams, err = streams.New(db, nil)") != 1 {
		t.Fatal(got)
	}
	testApp(t, app)

	app, root = javascriptApp(t)
	const own = "package streams\n\nimport \"io\"\n\ntype Streams struct{ io.Reader }\n\nfunc New(a, b string) (*Streams, error) { return &Streams{}, nil }\n"
	if err := root.MkdirAll("web/streams", 0700); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("web/streams/river.go", []byte(own), 0600); err != nil {
		t.Fatal(err)
	}
	if err := app.run(t.Context(), []string{"g", "live", "--sqlite"}); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Stat(streamsSource); err == nil || strings.Contains(javascriptFile(t, root, routesPath), "streams.New(") {
		t.Fatal("used another package's names")
	}
	testApp(t, app)
}

// Importing live without its pin would stop every script.
func TestLiveScriptNotes(t *testing.T) {
	t.Parallel()
	app, root := javascriptApp(t)
	if err := app.javascript(nil); err != nil {
		t.Fatal(err)
	}
	if notes, err := liveScriptNotes(root); err != nil || len(notes) != 0 {
		t.Fatal(notes, err)
	}
	pins := strings.Replace(javascriptFile(t, root, importmapSource), `"live":                       "live.js",`, "", 1)
	script := strings.Replace(javascriptFile(t, root, applicationJS), liveImport, "", 1)
	for path, src := range map[string]string{importmapSource: pins, applicationJS: script} {
		if err := root.WriteFile(path, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if notes, err := liveScriptNotes(root); err != nil || len(notes) != 2 || !strings.Contains(notes[0], "web.Pins") {
		t.Fatal(notes, err)
	}
}

// A worker has no request or controller. It broadcasts in the transaction that
// finishes its job.
func TestLiveWorker(t *testing.T) {
	t.Parallel()
	app, read, live := liveApp(t, []string{"g", "worker", "--sqlite"})
	if err := live(); err != nil {
		t.Fatal(err)
	}
	write := func(path string, body []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(app.path(path)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(app.path(path), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	source := read(streamsSource)
	for old, added := range map[string]string{
		"\t*turbo.Streams[int64]\n":          "\tNews turbo.Stream[string]\n",
		"live.Public[int64](\"products\")\n": "\ts.News, err = live.Public[string](\"news\")\n",
	} {
		if strings.Count(source, old) != 1 {
			t.Fatal(source)
		}
		source = strings.Replace(source, old, old+added, 1)
	}
	write(streamsSource, []byte(source))
	for name, dest := range map[string]string{"announce.go": "web/news.go", "announce_test.go": "web/news_test.go"} {
		body, err := readSource("testdata", name)
		if err != nil {
			t.Fatal(err)
		}
		write(dest, body)
	}
	write("web/views/news/_headline.html.grail", []byte("<li id=\"{{ DomID(\"headline\", data) }}\">{{ data }}</li>\n"))
	testApp(t, app)
}

const streamSecrets = `package streams

import (
	"strings"
	"testing"
)

func TestEarlierSecrets(t *testing.T) {
	t.Setenv("SECRET_KEY_BASE_PREVIOUS", strings.Repeat("a", 32)+" "+strings.Repeat("b", 32))
	if _, err := New(nil, nil); err != nil {
		t.Error(err)
	}
	t.Setenv("SECRET_KEY_BASE_PREVIOUS", "short")
	if _, err := New(nil, nil); err == nil {
		t.Error("the streams ignore earlier secrets")
	}
}
`

const signInSecrets = `package controllers

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEarlierSecrets(t *testing.T) {
	old, current := strings.Repeat("a", 32), strings.Repeat("b", 32)
	browser := func(secret, previous string) KnownBrowser {
		t.Setenv("SECRET_KEY_BASE", secret)
		t.Setenv("SECRET_KEY_BASE_PREVIOUS", previous)
		known, err := newKnownBrowser()
		if err != nil {
			t.Fatal(err)
		}
		return known
	}
	remembers := func(writer, reader KnownBrowser) bool {
		r, w := httptest.NewRequest("GET", "https://shop.example/", nil), httptest.NewRecorder()
		if err := writer.Remember(w, r, "ada"); err != nil {
			t.Fatal(err)
		}
		for _, cookie := range w.Result().Cookies() {
			r.AddCookie(cookie)
		}
		return reader.guesses(r, "ada") != addressKey("ada")
	}
	before, after, rotating := browser(old, ""), browser(current, ""), browser(current, old)
	if !remembers(before, rotating) || remembers(before, after) || !remembers(rotating, after) || remembers(rotating, before) {
		t.Error("an earlier secret should read and the current one write")
	}
	t.Setenv("SECRET_KEY_BASE_PREVIOUS", "short")
	if _, err := newKnownBrowser(); err == nil {
		t.Error("accepted a short secret")
	}
}
`
