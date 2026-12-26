package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

type ParcelActions struct {
	Controller
	filtered string
}

func (*ParcelActions) Filters() Filters[*ParcelActions] {
	return Filters[*ParcelActions]{{
		Only:   []string{"DELETE archive", "GET export"},
		Before: func(c *ParcelActions, _ context.Context) (Response, error) { c.filtered = "filtered "; return nil, nil },
	}}
}

func (c *ParcelActions) say(name string) func(*ParcelActions, context.Context) (Response, error) {
	return func(c *ParcelActions, _ context.Context) (Response, error) {
		return RenderText(c.filtered+name+" "+c.Request.PathValue("id")+c.Request.PathValue("option"), 200), nil
	}
}

func TestMemberActions(t *testing.T) {
	var c *ParcelActions
	actions := BindActions(ParcelActions{}, Methods[*ParcelActions]{
		Show: c.say("show"),
		Member: Custom[*ParcelActions]{
			"POST archive": c.say("archive"), "DELETE archive": c.say("restore"), "PATCH options/{option}": c.say("rename"),
		},
		Collection: Custom[*ParcelActions]{"GET export": c.say("export")},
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

	only := BindActions(ParcelActions{}, Methods[*ParcelActions]{Member: Custom[*ParcelActions]{"DELETE archive": c.say("restore")}, Custom: Custom[*ParcelActions]{"GET export": c.say("export")}})
	single := http.NewServeMux()
	NewRoutes(single).Resource("parcel", only)
	w := httptest.NewRecorder()
	single.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "DELETE", "/parcel/archive", nil))
	if w.Body.String() != "filtered restore " {
		t.Error("a singular resource lost its action", w)
	}
}

type parcelPhotos struct{ ParcelActions }

// A parent's filter can select routes that only the parent has.
func TestInheritedMemberFilter(t *testing.T) {
	chains, err := controllerFilters[parcelPhotos]([]string{"Show", "GET export"})
	if err != nil || len(chains["Show"]) != 0 || len(chains["GET export"]) != 1 {
		t.Error(chains, err)
	}
	// The parent itself still has to have them.
	if _, err := controllerFilters[ParcelActions]([]string{"Show"}); err == nil || err.Error() != `web: filter "" selects unknown action "DELETE archive" on web.ParcelActions` {
		t.Error(err)
	}
}

func TestMemberActionMistakes(t *testing.T) {
	var c *ParcelActions
	bind := func(member, collection string) Actions {
		methods := Methods[*ParcelActions]{Member: Custom[*ParcelActions]{"DELETE archive": c.say("")}, Collection: Custom[*ParcelActions]{"GET export": c.say("")}}
		methods.Member[member], methods.Collection[collection] = c.say(""), c.say("")
		return BindActions(ParcelActions{}, methods)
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
	if got := problem(func() { bind("POST archive", "POST archive") }); got != `web: invalid or duplicate action "POST archive" on web.ParcelActions` {
		t.Error(got)
	}
	if got := problem(func() { NewRoutes(http.NewServeMux()).Resource("parcel", bind("POST archive", "GET export")) }); got != "web: singular resource has no Collection. Put its actions in Member" {
		t.Error(got)
	}
}
