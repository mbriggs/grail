package webtest_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/web/webtest"
)

const submitPage = `<form id="edit" action="/items/3" method="post">
<input type="hidden" name="_method" value="patch"><input type="hidden" name="authenticity_token" value="secret">
<input name="name" value="Tea"><textarea name="notes">
one
two</textarea>
<select name="size"><option value="">Pick</option><option value="s">Small</option><option value="m" selected>Medium</option><option value="l" disabled>Large</option></select>
<select name="color"><option disabled>Pick</option><option> Dark  blue </option><option>Red</option></select>
<select name="tags[]" multiple><option selected>new</option><option>sale</option><option>old</option></select>
<select name="prompt"><option disabled selected>Pick</option><option>x</option></select>
<input type="hidden" name="live" value="0"><input type="checkbox" name="live" value="1" checked>
<input type="checkbox" name="ids[]" value="1"><input type="checkbox" name="ids[]" value="2" checked><input type="checkbox" name="ids[]" value="3">
<input type="checkbox" name="terms">
<input type="radio" name="role" value="admin" checked><input type="radio" name="role" value="staff">
<input name="line[]" value="a"><input name="line[]" value="b">
<input type="hidden" name="owner" value="7"><input type="file" name="photo">
<input name="off" value="x" disabled><datalist><select name="hint"><option>x</option></select></datalist>
<fieldset disabled><legend><input name="legend" value="in"></legend><input name="shut" value="x"></fieldset>
<template><input name="blank" value="x"></template><input name="moved" value="x" form="other">
<button type="button" name="toggle" value="x">Toggle</button>
<button name="then" value="show">Save</button><button name="then" value="new">Save and add</button>
<button formaction="/items/3/preview" formmethod="get">Preview</button></form>
<input name="outside" value="yes" form="edit">
<form action="/items/3" method="post"><input type="hidden" name="_method" value="delete"><button>Delete</button></form>
<form id="other" action="/search"><input name="q" value="tea"></form>
<form method="post"><input name="here" value="1"></form>
<template><form id="late"></form></template><form id="late" action="/late" method="post"><input type="hidden" name="_method" value="">
<input type="radio" name="r" value="a" checked><input type="radio" name="r" value="b" checked>
<select name="box" size="3"><option>s</option><option>m</option></select><select name="s[]"><option>a</option><option>b</option></select><select name="s[]"><option>a</option></select>
<button type="image" name="go" value="1">Go</button></form>
<input name="far" value="1" form="late"><form action="/picture" method="post"><input type="IMAGE" name="go" value="1"></form>
<form action="/upload" method="post" enctype="multipart/form-data"><input type="file" name="logo"><input name="alt"></form>
<form action="https://pay.example/" method="post"></form>
<form action="/twice" method="post"></form><form action="/twice" method="post"></form>`

func TestSubmit(t *testing.T) {
	t.Parallel()
	var sent string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/page" && r.Method == "GET" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			testcases.WriteString(t, w, submitPage)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := r.ParseMultipartForm(1 << 20); err != nil && err != http.ErrNotMultipart { //nolint:errorlint,gosec // It returns that error bare, and the body is limited above.
			t.Error(err)
		}
		sent = r.Method + " " + r.URL.RequestURI() + " "
		if r.Method == "POST" {
			sent += r.PostForm.Encode()
		}
		if multipart := r.MultipartForm != nil; multipart != (r.URL.Path == "/upload") {
			t.Error(r.URL, "sent as multipart:", multipart)
		}
		w.WriteHeader(303)
	})
	submit := func(t testing.TB, action string, changes url.Values) string {
		t.Helper()
		sent = ""
		webtest.New(t, h, "https://shop.example").Submit("/page?tab=2", action, changes, 303)
		return sent
	}
	parse := func(got string) url.Values {
		values, err := url.ParseQuery(got[strings.LastIndex(got, " ")+1:])
		if err != nil {
			t.Fatal(err)
		}
		return values
	}

	untouched := submit(t, "PATCH /items/3", nil)
	want := url.Values{
		"_method": {"patch"}, "authenticity_token": {"secret"}, "name": {"Tea"}, "notes": {"one\r\ntwo"}, "size": {"m"},
		"color": {"Dark blue"}, "tags[]": {"new"}, "live": {"0", "1"}, "ids[]": {"2"}, "role": {"admin"}, "line[]": {"a", "b"},
		"owner": {"7"}, "photo": {""}, "legend": {"in"}, "then": {"show"}, "outside": {"yes"},
	}
	if untouched != "POST /items/3 "+want.Encode() {
		t.Fatalf("got  %s\nwant %s", untouched, want.Encode())
	}
	changed := parse(submit(t, "PATCH /items/3", url.Values{
		"name": {"Mug"}, "size": {""}, "tags[]": {"old", "sale"}, "live": {"0"}, "ids[]": {"1", "3"}, "terms": {"on"},
		"role": {"staff"}, "line[]": {"c", "d"}, "owner": {"9"}, "then": {"new"}, "notes": nil, "color": {"Red"},
	}))
	for name, values := range map[string]string{
		"name": "Mug", "size": "", "tags[]": "sale old", "live": "0", "ids[]": "1 3", "terms": "on", "role": "staff",
		"line[]": "c d", "owner": "9", "then": "new", "notes": "", "color": "Red", "authenticity_token": "secret",
	} {
		if got, sent := changed[name]; !sent || strings.Join(got, " ") != values {
			t.Errorf("%s sent %q, want %q", name, got, values)
		}
	}
	if got := parse(submit(t, "PATCH /items/3", url.Values{"live": {"1"}, "ids[]": nil, "tags[]": nil})); strings.Join(got["live"], " ") != "0 1" || got.Has("ids[]") || got.Has("tags[]") {
		t.Error(got)
	}
	for action, want := range map[string]string{
		"DELETE /items/3": "POST /items/3 _method=delete",
		"/search":         "GET /search?moved=x&q=tea ",
		"/page?tab=2":     "POST /page?tab=2 here=1",
		"POST /late":      "POST /late _method=&far=1&go=1&r=b&s%5B%5D=a&s%5B%5D=a",
		"/picture":        "POST /picture ",
	} {
		if got := submit(t, action, nil); got != want {
			t.Errorf("%s sent %q, want %q", action, got, want)
		}
	}
	if got := submit(t, "/items/3/preview", url.Values{"name": {"Mug"}}); !strings.HasPrefix(got, "GET /items/3/preview?") || !strings.Contains(got, "name=Mug") || strings.Contains(got, "then=") {
		t.Error("the button's own address was not used", got)
	}
	if got := submit(t, "/upload", url.Values{"alt": {"Logo"}}); got != "POST /upload alt=Logo&logo=" {
		t.Error(got)
	}

	if got := parse(submit(t, "/late", url.Values{"box": nil, "r": {"a"}})); got.Has("box") || got.Get("r") != "a" {
		t.Error(got)
	}
	if got := parse(submit(t, "/late", url.Values{"box": {"m"}, "s[]": {"b", "a"}})); got.Get("box") != "m" || strings.Join(got["s[]"], " ") != "b a" {
		t.Error(got)
	}

	for want, tc := range map[string]struct {
		changes url.Values
		action  string
	}{
		`no form or button for "/nowhere"`:             {nil, "/nowhere"},
		`2 forms go to "/items/3". Put the method`:     {nil, "/items/3"},
		`2 forms go to "/twice"`:                       {nil, "/twice"},
		`leaves this site for https://pay.example/`:    {nil, "https://pay.example/"},
		`has no enabled control named "off"`:           {url.Values{"off": {"y"}}, "PATCH /items/3"},
		`has no enabled control named "shut"`:          {url.Values{"shut": {"y"}}, "PATCH /items/3"},
		`the list "size" needs one of ["" "s" "m"]`:    {url.Values{"size": {"l"}}, "PATCH /items/3"},
		`"ids[]" doesn't offer ["4"]`:                  {url.Values{"ids[]": {"1", "4"}}, "PATCH /items/3"},
		`"role" doesn't offer ["owner"]`:               {url.Values{"role": {"owner"}}, "PATCH /items/3"},
		`"role" doesn't offer ["staff"]`:               {url.Values{"role": {"admin", "staff"}}, "PATCH /items/3"},
		`"tags[]" doesn't offer ["sale"]`:              {url.Values{"tags[]": {"sale", "sale"}}, "PATCH /items/3"},
		`"live" doesn't offer ["0"]`:                   {url.Values{"live": {"0", "0"}}, "PATCH /items/3"},
		`more controls named "line[]"`:                 {url.Values{"line[]": {"a"}}, "PATCH /items/3"},
		`"line[]" doesn't offer ["c"]`:                 {url.Values{"line[]": {"a", "b", "c"}}, "PATCH /items/3"},
		`"photo" is a file. Send it with Multipart`:    {url.Values{"photo": {"a.png"}}, "PATCH /items/3"},
		`no form or button for "PATCH /items/3". The `: {url.Values{"then": {"missing"}}, "PATCH /items/3"},
	} {
		if got := failed(t, func(t testing.TB) { submit(t, tc.action, tc.changes) }); !strings.Contains(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// failed returns the message of the first Fatalf, which stops the helper as it
// would stop a test.
func failed(t *testing.T, run func(testing.TB)) (message string) {
	t.Helper()
	defer func() {
		if stopped, ok := recover().(stoppedTest); ok {
			message = string(stopped)
		}
	}()
	run(stoppingTest{t})
	return ""
}

type stoppedTest string

type stoppingTest struct{ testing.TB }

func (stoppingTest) Fatalf(format string, args ...any) {
	panic(stoppedTest(fmt.Sprintf(format, args...)))
}

func TestSubmitFrom(t *testing.T) {
	t.Parallel()
	opened := 0
	var sent []string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			opened++
			_, err := fmt.Fprintf(w, `<form method="post"><input type="hidden" name="challenge" value="%d"><input name="answer"></form>`, opened)
			if err != nil {
				t.Error(err)
			}
			return
		}
		sent = append(sent, r.URL.RequestURI()+" "+r.PostFormValue("challenge")+r.PostFormValue("answer"))
		w.WriteHeader(422)
		testcases.WriteString(t, w, `<form method="post"><input name="again" value="yes"></form>`)
	})
	client := webtest.New(t, h, "https://shop.example")
	page := client.Get("/key?step=2", 200)
	rejected := client.SubmitFrom(page, "/key?step=2", url.Values{"answer": {"a"}}, 422)
	client.SubmitFrom(page, "", url.Values{"answer": {"b"}}, 422)
	if got := strings.Join(sent, ","); got != "/key?step=2 1a,/key?step=2 1b" || opened != 1 {
		t.Error(got, opened)
	}
	if got := client.FormValues(rejected, "/key?step=2", nil).Encode(); got != "again=yes" {
		t.Error("the rejected page", got)
	}
	if got := client.NewSession().FormValues(page, "POST /", nil).Get("challenge"); got != "1" {
		t.Error("another session's page", got)
	}
}

func TestConcurrentRequests(t *testing.T) {
	t.Parallel()
	client := webtest.New(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }), "https://shop.example")
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() { client.Get("/", 204) })
	}
	all.Wait()
}

func TestPress(t *testing.T) {
	t.Parallel()
	const page = `<form action="/hold" method="post"><input type="hidden" name="kind" value="left"><button>They
 <b>unsubscribed</b></button></form>
<form action="/hold" method="post"><input type="hidden" name="kind" value="stop"><input name="note"><button name="then" value="a">Stop email</button><button name="then" value="b" disabled>Stop all</button></form>
<form action="/other" method="post"><input type="submit" name="s" value="Save"><input type="submit" name="t"><input type="image" name="u" alt="Find"><button aria-label="Close menu">x</button><button type="button">Toggle</button></form>
<form action="/a" method="post"><button>Delete</button></form><form action="/b" method="post"><button>Delete</button></form><form method="post"></form>`
	var sent string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			testcases.WriteString(t, w, page)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		sent = r.URL.Path + " " + r.PostForm.Encode()
		w.WriteHeader(303)
	})
	press := func(t testing.TB, label string, changes url.Values) string {
		t.Helper()
		sent = ""
		webtest.New(t, h, "https://shop.example").Press("/customers/1", label, changes, 303)
		return sent
	}
	for label, want := range map[string]string{
		"They unsubscribed": "/hold kind=left", "Stop email": "/hold kind=stop&note=late&then=a", "Save": "/other s=Save",
		"Submit": "/other t=", "Find": "/other ", "Close menu": "/other ",
	} {
		var changes url.Values
		if label == "Stop email" {
			changes = url.Values{"note": {"late"}}
		}
		if got := press(t, label, changes); got != want {
			t.Errorf("%s sent %q, want %q", label, got, want)
		}
	}
	for want, tc := range map[string]struct {
		label   string
		changes url.Values
	}{
		`no enabled button says "Stop all"`: {"Stop all", nil},
		`no enabled button says "Toggle"`:   {"Toggle", nil},
		`2 buttons say "Delete"`:            {"Delete", nil},
		`no enabled control named "other"`:  {"Stop email", url.Values{"other": {"x"}}},
		`press another button`:              {"Stop email", url.Values{"then": {"z"}}},
	} {
		if got := failed(t, func(t testing.TB) { press(t, tc.label, tc.changes) }); !strings.Contains(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// An action that sends people back finds the page from its Referer.
func TestSubmitReferer(t *testing.T) {
	policy, head, rel, got := "", "", "", ""
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/send" {
			got = strings.Join(r.Header.Values("Referer"), " ")
			return
		}
		if policy != "" {
			w.Header().Set("Referrer-Policy", policy)
		}
		method := "get"
		if r.URL.Query().Get("method") == "post" {
			method = "post"
		}
		_, _ = fmt.Fprintf(w, `%s<form action="/send" method="%s" rel="%s"><button>Send</button></form>`, head, method, rel)
	})
	s := webtest.New(t, handler, "https://shop.example")
	const page = "/items/a%2Fb?method="
	for _, method := range []string{"get", "post"} {
		want := "https://shop.example" + page + method
		for sent, submit := range map[string]func(){
			"Submit":     func() { s.Submit(page+method, "/send", nil, 200) },
			"Press":      func() { s.Press(page+method, "Send", nil, 200) },
			"SubmitFrom": func() { s.SubmitFrom(s.Get(page+method, 200), "/send", nil, 200) },
		} {
			if submit(); got != want {
				t.Errorf("%s of a %s form came from %q, want %q", sent, method, got, want)
			}
		}
	}
	for name, want := range map[string]string{
		"no-referrer": "", "same-origin": "https://shop.example" + page + "post", "strict-origin": "https://shop.example/",
		"no-referrer, origin": "https://shop.example/", "no-referrer, unheard-of": "",
	} {
		policy = name
		if s.Submit(page+"post", "/send", nil, 200); got != want {
			t.Errorf("with %q it came from %q, want %q", name, got, want)
		}
	}
	policy = ""
	if s.Submit(page+"post&q="+strings.Repeat("a", 4096), "/send", nil, 200); got != "https://shop.example/" {
		t.Error("a long address came as", len(got), "bytes")
	}
	for name, set := range map[string]func(){
		"meta": func() { head = `<meta name="Referrer" content="no-referrer">` },
		"rel":  func() { rel = "noopener NoReferrer" },
	} {
		head, rel = "", ""
		set()
		if s.Press(page+"post", "Send", nil, 200); got != "" {
			t.Errorf("with a %s that opts out it came from %q", name, got)
		}
	}
	head, rel = "", ""
	if s.SubmitFrom(s.NewSession().Get(page+"post", 200), "/send", nil, 200); got != "" {
		t.Error("another session's page came from", got)
	}
}
