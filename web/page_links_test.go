package web

import (
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/mbriggs/grail/helper"
)

type pager struct{ previous, next int64 }

func (p pager) Previous() int64 { return p.previous }
func (p pager) Next() int64     { return p.next }

func TestPageLinks(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		at      string
		page    pager
		options []PageLinksOptions
		want    string
	}{
		{"/posts", pager{}, nil, ""},
		{"/posts", pager{0, 2}, nil, `<nav aria-label="Pages"><a href="/posts?page=2" rel="next">Next</a></nav>`},
		{"/posts?page=2&q=a%26b", pager{1, 3}, nil, `<nav aria-label="Pages"><a href="/posts?q=a%26b" rel="prev">Previous</a> <a href="/posts?page=3&amp;q=a%26b" rel="next">Next</a></nav>`},
		{"/a%2Fb/posts?page=9", pager{8, 0}, []PageLinksOptions{{Previous: "<Zurück", Attrs: helper.Attrs{Class: "pages", Aria: map[string]any{"label": "Seiten"}}}},
			`<nav class="pages" aria-label="Seiten"><a href="/a%2Fb/posts?page=8" rel="prev">&lt;Zurück</a></nav>`},
	} {
		c := &Controller{Request: httptest.NewRequestWithContext(t.Context(), "GET", tt.at, nil)}
		if got, err := c.RequestHelpers().PageLinks(tt.page, tt.options...); err != nil || string(got) != tt.want {
			t.Errorf("%s: %s %v\nwant %s", tt.at, got, err, tt.want)
		}
	}
	for query, want := range map[string]int64{"": 1, "page=": 1, "page=3": 3, "page=0": 1, "page=-2": 1, "page=x": 1, "page=99999999999999999999": 1, "page=2&page=3": 2} {
		values, err := url.ParseQuery(query)
		if err != nil {
			t.Fatal(err)
		}
		if got := (&Controller{Query: values}).PageNumber(); got != want {
			t.Errorf("%q: %d, want %d", query, got, want)
		}
	}
}
