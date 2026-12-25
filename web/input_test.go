package web_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/params"
	"github.com/mbriggs/grail/web"
)

func FuzzLocalPath(f *testing.F) {
	for _, target := range []string{"/", "/rooms?q=a%5Cb#end", "/%2Fhost", "/%5chost", "/a/%2e./b", "//other", "/x%00", "/%ff", "/%"} {
		f.Add(target)
	}
	base := &url.URL{Scheme: "https", Host: "shop.test", Path: "/sign-in"}
	f.Fuzz(func(t *testing.T, target string) {
		r := httptest.NewRequestWithContext(t.Context(), "POST", base.String(), nil)
		w := httptest.NewRecorder()
		err := (&web.Controller{Request: r}).Redirect(target)(w)
		if !web.LocalPath(target) {
			w.WriteHeader(http.StatusBadRequest)
			if err == nil || w.Code != 400 || len(w.Header()) != 0 || w.Body.Len() != 0 {
				t.Fatal("rejected target committed a response")
			}
			return
		}
		location := w.Header().Get("Location")
		if err != nil || w.Code != 303 || location != target {
			t.Fatal(w.Code, location, err)
		}
		ref, err := url.Parse(location)
		if err != nil {
			t.Fatal(err)
		}
		dest := base.ResolveReference(ref)
		// A query may decode to any bytes, but the header stays printable ASCII.
		printable := !strings.ContainsFunc(location, func(r rune) bool { return r <= ' ' || r > '~' })
		decoded := ref.Path + ref.Fragment
		parts := strings.Split(ref.Path, "/")
		if !printable || !utf8.ValidString(decoded) || strings.IndexFunc(decoded, unicode.IsControl) >= 0 ||
			dest.Scheme != base.Scheme || dest.Host != base.Host || dest.User != nil || ref.IsAbs() ||
			!strings.HasPrefix(ref.Path, "/") || strings.HasPrefix(ref.Path, "//") || strings.Contains(ref.Path, `\`) ||
			slices.Contains(parts, ".") || slices.Contains(parts, "..") {
			t.Fatalf("invalid local destination %q resolved to %q", location, dest)
		}
	})
}

func FuzzFormControls(f *testing.F) {
	type item struct {
		Name   string `db:"name" form:"name" label:"Name"`
		Active bool   `db:"active" form:"active" label:"Active"`
		Admin  bool   `db:"admin"`
	}
	const name = model.Field[item, string]("name")
	const active = model.Field[item, bool]("active")
	bind := web.RecordForm[item, item]("item")
	edit := params.Permit(name, active).WithRoot("item")
	// Only exact flat names can set these two controls. Reject a component
	// or suffix even in the presence of a valid value for the same field.
	alternate := regexp.MustCompile(`(?s)^item\[(name|active)(\([0-9]+[if]?\)\]|\].)`)
	for _, body := range []string{"", "item[active]=0", "item[active]=0&item[active]=1&item[name]=Tea&item[admin]=1", "item[active]=1&item[active]=0", "item[active]=0&item[name]=a&item[name]=a", "item[name]=%00&item[active]=0", "item[name]=%FF&item[active]=0"} {
		f.Add(body)
	}
	f.Fuzz(func(t *testing.T, body string) {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/items/7?item[active]=1&item[name]=query", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if r.ParseForm() != nil {
			return
		}
		flat := true
		for key := range r.PostForm {
			if alternate.MatchString(key) {
				flat = false
			}
		}
		form, controls := bind(web.Paths("/items").Form(7), item{Name: "old", Active: true}, r)
		title, checked := controls.Name, controls.Active
		names, flags := r.PostForm["item[name]"], r.PostForm["item[active]"]
		raw := r.PostForm.Get("item[name]")
		on := slices.Equal(flags, []string{"0", "1"})
		// Partial edits preserve omission and accept single boolean scalars.
		old := item{Name: "old", Active: true}
		want := old
		partial := flat && (len(names) > 0 || len(flags) > 0) && len(names) <= 1 && utf8.ValidString(raw) && !strings.ContainsRune(raw, 0)
		if len(names) > 0 {
			want.Name = raw
		}
		switch {
		case len(flags) == 0:
		case on, slices.Equal(flags, []string{"1"}), slices.Equal(flags, []string{"true"}):
			want.Active = true
		case slices.Equal(flags, []string{"0"}), slices.Equal(flags, []string{"false"}):
			want.Active = false
		default:
			partial = false
		}
		if !partial {
			want = old
		}
		got, err := edit.Apply(old, r.PostForm)
		if (err == nil) != partial || got != want || partial && edit.Supplied(r.PostForm, active) != (len(flags) != 0) {
			t.Fatalf("partial edit %q: %+v, %v", body, got, err)
		}
		valid := flat && (on || slices.Equal(flags, []string{"0"})) && len(names) <= 1 && utf8.ValidString(raw) && !strings.ContainsRune(raw, 0)
		if form.OK() != valid || checked != on || valid && title != raw || len(form.Fields) != 2 || form.Fields[0].Value != raw {
			t.Fatalf("body %q: fields %+v", body, form.Fields)
		}
	})
}
