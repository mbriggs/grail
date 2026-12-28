package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mbriggs/grail/internal/naming"
)

// addRoutes gives a table's controller actions besides the seven standard ones.
func (r *resource) addRoutes(members, collections []string) error {
	for i, route := range slices.Concat(members, collections) {
		action, err := customAction(route, i < len(members))
		if err != nil {
			return err
		}
		if slices.Contains(tableActions, naming.Snake(action.Name)) {
			return fmt.Errorf("%s is a standard action. Choose it with --only", strings.ToLower(action.Name))
		}
		if why := r.takenAction(action.Name); why != "" {
			return fmt.Errorf("can't generate %s: %s", action.Name, why)
		}
		if slices.ContainsFunc(r.Extra, func(a routedAction) bool { return a.Name == action.Name }) {
			return fmt.Errorf("%s is listed twice", action.Name)
		}
		r.Extra = append(r.Extra, action)
	}
	return nil
}

// ExtraRoutes groups the actions by their field in web.Methods.
func (r resource) ExtraRoutes() map[string][]routedAction {
	routes := map[string][]routedAction{}
	for _, action := range r.Extra {
		kind := "Collection"
		if action.ID {
			kind = "Member"
		}
		routes[kind] = append(routes[kind], action)
	}
	return routes
}

// ExtraWrites reports an action that changes something.
func (r resource) ExtraWrites() bool {
	return slices.ContainsFunc(r.Extra, func(a routedAction) bool { return !a.Reads() })
}

func (r resource) extraViews() map[string][]byte {
	views := map[string][]byte{}
	for _, page := range r.Extra {
		if page.Reads() {
			views["web/views/"+r.Pages+"/"+page.Page+".html.grail"] = []byte("<h2>" + sentence(page.Page) + "</h2>\n")
		}
	}
	return views
}

// extraNote says what is left to do for the added actions.
func (r resource) extraNote() string {
	if len(r.Extra) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Finish these actions in the controller, link to them from a page and test them. The generated test leaves them out:\n")
	for _, action := range r.Extra {
		at := "/" + r.Pages
		if r.Under != nil {
			at = "/" + r.ParentPath() + "/{" + r.Under.Column + "}/" + r.Leaf()
		}
		if action.ID {
			at += "/{id}"
		}
		fmt.Fprintf(&b, "\n\t%-6s %s/%s", action.Method, at, action.Route)
	}
	return b.String()
}
