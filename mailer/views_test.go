package mailer_test

import (
	"errors"
	"html/template"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/mailer"
)

type greeting struct {
	wait func()
	err  error
}

func (g greeting) Name(name string) (string, error) {
	if g.wait != nil {
		g.wait()
	}
	return name, g.err
}

func greetingFiles(rev string) fstest.MapFS {
	return fstest.MapFS{
		"user_mailer/welcome.text.grail": {Data: []byte(rev + `{% render "name", data %}`)},
		"user_mailer/_name.text.grail":   {Data: []byte(`{{ view.Name(data) }}`)},
		"user_mailer/welcome.html.grail": {Data: []byte(rev + `{% render "name", data %}`)},
		"user_mailer/_name.html.grail":   {Data: []byte(`<b>{{ data }}</b>`)},
		"layouts/mailer.text.grail":      {Data: []byte(rev + `[{{ data }}]`)},
		"layouts/mailer.html.grail":      {Data: []byte(rev + `<main>{{ data }}</main>`)},
	}
}

func TestMailViews(t *testing.T) {
	v, err := mailer.LoadViews[greeting, string](greetingFiles("1"), "user_mailer/welcome")
	if err != nil {
		t.Fatal(err)
	}
	const name = "O'Brien & <Tea>"
	m := mailer.Message{Recipient: "hello@example.org", Subject: "Welcome"}
	check := func(got mailer.Message, err error, rev string) {
		t.Helper()
		want := m
		want.Body = rev + "[" + rev + name + "]"
		want.HTML = template.HTML(rev + "<main>" + rev + "<b>O&#39;Brien &amp; &lt;Tea&gt;</b></main>")
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatal(got, err)
		}
	}
	// Reload after the text layout and HTML were selected but before either
	// body is finished. This render must finish on its original snapshot.
	entered, resume := make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	var first mailer.Message
	var failure error
	go func() {
		defer close(done)
		first, failure = v.Render(greeting{wait: func() { close(entered); <-resume }}, name, m)
	}()
	select {
	case <-entered:
	case <-done:
		t.Fatal("text helper skipped", failure)
	}
	err = v.Reload(greetingFiles("2"))
	close(resume)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	check(first, failure, "1")
	for _, path := range []string{"user_mailer/_name.text.grail", "user_mailer/_name.html.grail", "layouts/mailer.text.grail", "layouts/mailer.html.grail"} {
		bad := greetingFiles("3")
		bad[path].Data = []byte("{{ data.Unknown }}")
		if err := v.Reload(bad); err == nil || !strings.Contains(err.Error(), path) {
			t.Fatal(path, err)
		}
		got, err := v.Render(greeting{}, name, m)
		check(got, err, "2")
	}
	fail := errors.New("helper failed")
	for _, path := range []string{"user_mailer/_name.text.grail", "user_mailer/_name.html.grail"} {
		files := greetingFiles("4")
		files["user_mailer/_name.text.grail"].Data = []byte("text")
		files[path].Data = []byte("partial {{ view.Name(data) }}")
		if err := v.Reload(files); err != nil {
			t.Fatal(err)
		}
		got, err := v.Render(greeting{err: fail}, name, m)
		if !errors.Is(err, fail) || !reflect.DeepEqual(got, mailer.Message{}) {
			t.Fatal(got, err)
		}
	}
}

func TestMailFormatBoundary(t *testing.T) {
	for _, path := range []string{"user_mailer/welcome.text.grail", "user_mailer/welcome.html.grail", "user_mailer/_name.text.grail", "user_mailer/_name.html.grail"} {
		files := greetingFiles("")
		delete(files, path)
		if _, err := mailer.LoadViews[greeting, string](files, "user_mailer/welcome"); err == nil || !strings.Contains(err.Error(), path) {
			t.Fatal(path, err)
		}
	}
	files := greetingFiles("")
	files["user_mailer/_name.text.grail"].Data = []byte("{% view.Wrap() do %}{{ data }}{% end %}")
	if _, err := mailer.LoadViews[greeting, string](files, "user_mailer/welcome"); err == nil || !strings.Contains(err.Error(), "HTML block") {
		t.Fatal(err)
	}
}

// A template can own the scheme while a mailer supplies just the content
// ID. Keep dynamic schemes filtered even for mail rendered outside HTTP.
func TestMailImageSource(t *testing.T) {
	files := fstest.MapFS{
		"notice.text.grail": {Data: []byte("In stock")},
		"notice.html.grail": {Data: []byte(`<img src="cid:{{ data }}"><img src="{{ data }}">`)},
	}
	views, err := mailer.LoadViews[greeting, string](files, "notice")
	if err != nil {
		t.Fatal(err)
	}
	msg, err := views.Render(greeting{}, "badge-1@example.org", mailer.Message{})
	if err != nil || !strings.HasPrefix(string(msg.HTML), `<img src="cid:badge-1@example.org">`) {
		t.Fatal(msg.HTML, err)
	}
	msg, err = views.Render(greeting{}, `javascript:alert(1)" onerror="bad`, mailer.Message{})
	if err != nil || strings.Contains(string(msg.HTML), `" onerror=`) || !strings.HasSuffix(string(msg.HTML), `<img src="#ZgotmplZ">`) {
		t.Fatal(msg.HTML, err)
	}
}
