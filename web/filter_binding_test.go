package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type SessionBase struct {
	Controller
	member string
}

func (*SessionBase) Filters() Filters[*SessionBase] {
	return Filters[*SessionBase]{{Name: "session", Before: (*SessionBase).Authenticate}}
}
func (c *SessionBase) Authenticate(context.Context) (Response, error) {
	if c.member != "" {
		panic("session reused")
	}
	c.member = c.Request.Header.Get("Member")
	if c.member == "" {
		return c.Redirect("/login"), nil
	}
	return nil, nil
}

type CatalogBase struct{ SessionBase }
type catalogActions struct {
	CatalogBase
	product string
}

// Neither shadowing the method nor adding local filters can erase the
// parent's check. CatalogBase promotes the parent declaration unchanged.
func (c *catalogActions) Authenticate(context.Context) (Response, error) { panic("shadow") }
func (*catalogActions) Filters() Filters[*catalogActions] {
	return Filters[*catalogActions]{
		{Skip: "session", Only: []string{"Index"}},
		{Name: "product", Before: (*catalogActions).lookup, Except: []string{"Index"}},
	}
}
func (c *catalogActions) lookup(context.Context) (Response, error) {
	if c.member == "" {
		panic("private lookup before authentication")
	}
	c.product = c.Request.PathValue("id")
	return nil, nil
}

func (c *catalogActions) show(context.Context) (Response, error) {
	return func(w http.ResponseWriter) error {
		_, err := w.Write([]byte(c.member + "/" + c.product))
		return err
	}, nil
}

func TestFilterInheritance(t *testing.T) {
	var base catalogActions
	actions := BindActions(base, Methods[*catalogActions]{Index: (*catalogActions).show, Show: (*catalogActions).show})
	handler, index := actions.Show, actions.Index
	w := httptest.NewRecorder()
	index(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
	if w.Code != 200 || w.Body.String() != "/" {
		t.Fatal(w)
	}
	w = httptest.NewRecorder()
	handler(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
	if w.Code != 302 || w.Header().Get("Location") != "/login" {
		t.Fatal(w)
	}
	var wg sync.WaitGroup
	for member := 'A'; member < 'A'+32; member++ {
		wg.Go(func() {
			id := string(member)
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
			r.Header.Set("Member", id)
			r.SetPathValue("id", id)
			handler(w, r)
			if w.Code != 200 || w.Body.String() != id+"/"+id {
				t.Errorf("%s: %v", id, w)
			}
		})
	}
	wg.Wait()
	if base.Request != nil || base.product != "" || base.member != "" {
		t.Fatal("changed base")
	}
}

type badFilterController struct{ Controller }

func (*badFilterController) Filters() Filters[*SessionBase] { return nil }

type badFilterSignature struct{ Controller }

func (*badFilterSignature) Filters() {}

func TestFilterBindingErrors(t *testing.T) {
	type shared struct{ *SessionBase }
	type ambiguous struct {
		CatalogBase
		SessionBase
	}
	type private struct{ SessionBase }
	type hidden struct{ private }
	for _, build := range []func([]string) (map[string][]Filter[any], error){
		controllerFilters[badFilterController], controllerFilters[badFilterSignature],
		controllerFilters[shared], controllerFilters[ambiguous], controllerFilters[hidden],
	} {
		if _, err := build([]string{"show"}); err == nil {
			t.Error("accepted unsafe declaration")
		}
	}
	defer func() {
		if recover() == nil {
			t.Error("accepted unnamed action")
		}
	}()
	bindFiltered(nil, "typo", (*catalogActions).show)
}

type SessionAlias = SessionBase
type aliasController struct {
	SessionAlias
	SessionBase SessionBase // Deliberate collision with the type name.
}

func TestFilterParentAlias(t *testing.T) {
	actions := BindActions(aliasController{}, Methods[*aliasController]{
		Show: func(c *aliasController, _ context.Context) (Response, error) {
			if c.member != "Ada" || c.SessionBase.member != "" {
				t.Fatal("wrong parent")
			}
			return func(w http.ResponseWriter) error { w.WriteHeader(204); return nil }, nil
		},
	})
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	r.Header.Set("Member", "Ada")
	w := httptest.NewRecorder()
	actions.Show(w, r)
	if w.Code != 204 {
		t.Fatal(w)
	}
}

type FilterCollision struct{}

func (FilterCollision) Filters() {}

type shadowedSession struct {
	FilterCollision
	SessionBase
}

// Hiding one controller method does not make a shared pointer safe.
type sharedSession struct{ *SessionBase }

func (*sharedSession) ViewSnapshot() *ViewSnapshot { return nil }

func TestFilterBypass(t *testing.T) {
	t.Run("dispatch", func(t *testing.T) {
		w := httptest.NewRecorder()
		err := Dispatch(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil), shadowedSession{}, func(*shadowedSession, context.Context) (Response, error) {
			t.Fatal("unfiltered execution")
			return nil, nil
		})
		if err == nil || len(w.Header()) > 0 {
			t.Fatal(err, w)
		}
	})
	methods := Methods[*catalogActions]{Show: (*catalogActions).show, Index: (*catalogActions).show}
	wrap := func(h http.HandlerFunc) http.HandlerFunc { return h }
	for name, register := range map[string]func(){
		"unnamed": func() { Action(catalogActions{}, (*catalogActions).show) },
		"shared": func() {
			Action(sharedSession{&SessionBase{}}, func(*sharedSession, context.Context) (Response, error) { return nil, nil })
		},
		"promoted": func() {
			Action(shadowedSession{}, func(*shadowedSession, context.Context) (Response, error) { return nil, nil })
		},
		"typo":     func() { BindActions(catalogActions{}, methods).Custom("nope") },
		"selector": func() { BindActions(catalogActions{}, Methods[*catalogActions]{Show: (*catalogActions).show}) },
		"reserved": func() {
			m := methods
			m.Custom = map[string]func(*catalogActions, context.Context) (Response, error){"Index": m.Show}
			BindActions(catalogActions{}, m)
		},
		"wrappers": func() { BindActions(catalogActions{}, methods, wrap, nil) },
		"pointer":  func() { type broken struct{ *SessionBase }; BindActions(broken{}, Methods[*broken]{}) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("accepted unsafe binding")
				}
			}()
			register()
		})
	}
}

type LimitedBase struct{ Controller }

func (*LimitedBase) Filters() Filters[*LimitedBase] {
	return Filters[*LimitedBase]{
		{Name: "load", Only: []string{"Show", "Edit"}, Before: func(*LimitedBase, context.Context) (Response, error) { return nil, nil }},
	}
}

func TestInheritedSelector(t *testing.T) {
	type partial struct{ LimitedBase }
	if _, err := controllerFilters[partial]([]string{"Show"}); err == nil || !strings.Contains(err.Error(), `unknown action "Edit"`) {
		t.Fatal(err)
	}
	if _, err := controllerFilters[partial]([]string{"Show", "Edit"}); err != nil {
		t.Fatal(err)
	}
}

func TestCustomCollectionFilters(t *testing.T) {
	actions := BindActions(catalogActions{}, Methods[*catalogActions]{
		Index:  (*catalogActions).show,
		Custom: Custom[*catalogActions]{"Clear": (*catalogActions).show},
	})
	mux := http.NewServeMux()
	NewRoutes(mux).Resources("searches", "id", actions).Collection("DELETE", "clear", actions.Custom("Clear"))
	for _, tc := range []struct {
		method, path, member string
		body                 string
		status               int
	}{
		{method: "GET", path: "/searches", member: "", status: 200, body: "/"},
		{method: "DELETE", path: "/searches/clear", member: "", status: 303, body: ""},
		{method: "DELETE", path: "/searches/clear", member: "Ada", status: 200, body: "Ada/"},
		{method: "DELETE", path: "/searches/1", member: "Ada", status: 404, body: ""},
	} {
		r := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
		r.Header.Set("Member", tc.member)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != tc.status || tc.status == 200 && w.Body.String() != tc.body || tc.status == 303 && w.Header().Get("Location") != "/login" {
			t.Errorf("%v: %v", tc, w)
		}
	}
}
