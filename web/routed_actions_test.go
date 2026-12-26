package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

type parcelActions struct {
	Controller
	filtered string
}

func (*parcelActions) Filters() Filters[*parcelActions] {
	return Filters[*parcelActions]{{
		Only:   []string{"DELETE archive", "GET export"},
		Before: func(c *parcelActions, _ context.Context) (Response, error) { c.filtered = "filtered "; return nil, nil },
	}}
}

func (c *parcelActions) say(name string) func(*parcelActions, context.Context) (Response, error) {
	return func(c *parcelActions, _ context.Context) (Response, error) {
		return RenderText(c.filtered+name+" "+c.Request.PathValue("id")+c.Request.PathValue("option"), 200), nil
	}
}

func TestMemberActions(t *testing.T) {
	var c *parcelActions
	actions := BindActions(parcelActions{}, Methods[*parcelActions]{
		Show: c.say("show"),
		Member: Custom[*parcelActions]{
			"POST archive": c.say("archive"), "DELETE archive": c.say("restore"), "PATCH options/{option}": c.say("rename"),
		},
		Collection: Custom[*parcelActions]{"GET export": c.say("export")},
	})
	mux := http.NewServeMux()
	NewRoutes(mux).Scope("shops/{shop}").Resources("parcels", "id", actions)
	for request, want := range map[[2]string]string{
		{"GET", "7"}:             "200 show 7",
		{"POST", "7/archive"}:    "200 archive 7",
		{"DELETE", "7/archive"}:  "200 filtered restore 7",
		{"PATCH", "7/options/3"}: "200 rename 73",
		{"GET", "export"}:        "200 filtered export ",
		{"PUT", "7/archive"}:     "405 Method Not Allowed\n",
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), request[0], "/shops/1/parcels/"+request[1], nil))
		if got := fmt.Sprint(w.Code, " ", w.Body); got != want {
			t.Errorf("%v answered %q, want %q", request, got, want)
		}
	}

	only := BindActions(parcelActions{}, Methods[*parcelActions]{Member: Custom[*parcelActions]{"DELETE archive": c.say("restore")}, Custom: Custom[*parcelActions]{"GET export": c.say("export")}})
	single := http.NewServeMux()
	NewRoutes(single).Resource("parcel", only)
	w := httptest.NewRecorder()
	single.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "DELETE", "/parcel/archive", nil))
	if w.Body.String() != "filtered restore " {
		t.Error("a singular resource lost its action", w)
	}
}

func TestMemberActionMistakes(t *testing.T) {
	var c *parcelActions
	bind := func(member, collection string) Actions {
		methods := Methods[*parcelActions]{Member: Custom[*parcelActions]{"DELETE archive": c.say("")}, Collection: Custom[*parcelActions]{"GET export": c.say("")}}
		methods.Member[member], methods.Collection[collection] = c.say(""), c.say("")
		return BindActions(parcelActions{}, methods)
	}
	problem := func(register func()) (message string) {
		defer func() { message = fmt.Sprint(recover()) }()
		register()
		return ""
	}
	var got []string
	for _, key := range []string{"archive", "Post archive", "POST ", "POST /archive", "POST  archive"} {
		got = append(got, problem(func() { bind(key, "GET export") }))
	}
	const advice = " needs a method and a relative path, such as \"POST archive\""
	if want := []string{`web: action "archive"` + advice, `web: action "Post archive"` + advice, `web: action "POST "` + advice, `web: action "POST /archive"` + advice, `web: action "POST  archive"` + advice}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	// A filter couldn't tell these two apart.
	if got := problem(func() { bind("POST archive", "POST archive") }); got != `web: invalid or duplicate action "POST archive"` {
		t.Error(got)
	}
	if got := problem(func() { NewRoutes(http.NewServeMux()).Resource("parcel", bind("POST archive", "GET export")) }); got != "web: singular resource has no Collection. Put its actions in Member" {
		t.Error(got)
	}
}
