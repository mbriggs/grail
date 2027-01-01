package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jinzhu/inflection"
	"github.com/mbriggs/grail/recordgen"
)

var tableActions = []string{"index", "show", "new", "create", "edit", "update", "destroy"}

// Has reports whether to write an action for the rows of a table.
func (r resource) Has(action string) bool { return !r.Without[action] }

// RouteCheck is what the generated test asks of each page. Without a list, the heading of a
// generated layout links to an address that has no route.
func (r resource) RouteCheck() string {
	if r.Has("index") {
		return "AssertRoutes"
	}
	return "AssertFormRoutes"
}

// Forms reports whether a visitor can fill in a record.
func (r resource) Forms() bool { return r.Has("new") || r.Has("edit") }

func (r resource) kept() []string {
	return slices.DeleteFunc(slices.Clone(tableActions), func(action string) bool { return !r.Has(action) })
}

// keepOnly reads --only index,show. Without it, a controller has every action.
func (r *resource) keepOnly(list string) error {
	if list == "" {
		return nil
	}
	r.Chosen, r.Without = true, map[string]bool{}
	chosen := strings.Split(strings.ToLower(list), ",")
	for _, action := range chosen {
		if !slices.Contains(tableActions, action) {
			return fmt.Errorf("--only takes %s, not %q", strings.Join(tableActions, ", "), action)
		}
	}
	for _, action := range tableActions {
		if !slices.Contains(chosen, action) {
			r.Without[action] = true
		}
	}
	switch {
	case r.Has("new") != r.Has("create"):
		return errors.New("new shows the form that create saves, so --only needs both or neither")
	case r.Has("edit") != r.Has("update"):
		return errors.New("edit shows the form that update saves, so --only needs both or neither")
	case !r.Has("index") && (r.Has("destroy") || !r.Has("show")):
		return errors.New("--only needs index, or show without destroy. Saving and deleting return to one of those pages")
	}
	return nil
}

// leaveOutNew drops the form for a new row when it can't fill in every required column.
func (r *resource) leaveOutNew(missing []string) ([]string, error) {
	if len(missing) == 0 || !r.Has("new") {
		return nil, nil
	}
	if r.Chosen {
		return nil, fmt.Errorf("create needs %s, which a new row can't go without. Name each one or leave out new and create", strings.Join(missing, ", "))
	}
	r.Without = map[string]bool{"new": true, "create": true}
	return missing, nil
}

// fieldKind names the scaffold's kind for a column, or says why no page can have it.
func (r resource) fieldKind(record existingRecord, column recordColumn) (kind, why string) {
	if !r.Forms() {
		return record.display(column)
	}
	return record.control(column)
}

// Views lists the pages that the controller loads.
func (r resource) Views() string {
	var views []string
	for _, view := range []struct{ action, name string }{
		{"index", "index"}, {"show", "show"}, {"new", r.FormVariable() + "Forms.New"}, {"edit", r.FormVariable() + "Forms.Edit"},
	} {
		if r.Has(view.action) {
			views = append(views, view.name)
		}
	}
	for _, page := range r.Extra {
		if page.Reads() {
			views = append(views, page.Variable())
		}
	}
	return strings.Join(views, ",")
}

// Value prints the field in a view, where row holds the record.
func (f resourceField) Value(row string) string {
	field, shown := f.Name, f.Name+f.Display
	if f.Association != "" {
		field, shown = f.Association, f.Association+"."+f.ChoiceName()
	}
	value := "{{ " + row + "." + shown + " }}"
	if f.Nullable && field != shown {
		return "{% if " + row + "." + field + " != nil %}" + value + "{% end %}"
	}
	return value
}

// Names tells one record from another in a sentence, by its first column if that is
// text that can't be missing, and by its ID otherwise.
func (r resource) Names(words, row string) string {
	f := r.Heading()
	if f.Type != "string" || f.Nullable || f.Association != "" {
		return `"` + words + ` #" + ` + row + ".ID"
	}
	return `"` + words + ` " + ` + row + "." + f.Name
}

// PageTitle names a record's own page. Its text stands alone, without the kind of record.
func (r resource) PageTitle() string {
	name := r.Names(r.ModelLabel(), "data")
	if text, ok := strings.CutPrefix(name, `"`+r.ModelLabel()+` " + `); ok {
		return text
	}
	return name
}

// named tells apart the buttons and links that say the same thing in every row.
func (r resource) named(verb, row string) string {
	return ", aria: {label: " + r.Names(verb+" "+r.ModelWords(), row) + "}"
}

// EditLink opens the record in one row of a list.
func (r resource) EditLink(row string) string {
	return `{{ LinkTo("Edit ` + r.ModelWords() + `", view.Paths.Edit(` + row + ".ID)" + r.named("Edit", row) + ") }}"
}

// DeleteButton deletes the record in one row of a list.
func (r resource) DeleteButton(row string) string {
	return r.deleteButton(row, r.named("Delete", row))
}

// DeleteShown deletes the only record on its page.
func (r resource) DeleteShown() string { return r.deleteButton("data", "") }

func (r resource) deleteButton(row, options string) string {
	path, label := "view.Paths.Show("+row+".ID)", `"Delete `+r.ModelWords()+`"`
	if r.LockType == "" {
		return "{{ ButtonTo(" + label + ", " + path + `, method: "delete"` + options + ") }}"
	}
	return "{% FormTag(" + path + `, method: "delete") do |f| %}
  {{ HiddenFieldTag("version", ` + row + `.LockVersion) }}
  {{ f.Submit(` + label + options + `) }}
{% end %}`
}

// RowHelper names the test function that finds a record. The controller's name keeps
// it apart from another controller for the same table.
func (r resource) RowHelper() string {
	first, rest, _ := strings.Cut(r.slug(), "_")
	return first + recordgen.GoName(rest) + "Row"
}

// OpensRecord reports an action for one record.
func (r resource) OpensRecord() bool { return r.Has("show") || r.Has("edit") || r.Has("destroy") }

// FormatsID reports whether the partial controller's test puts an ID in a path or a form.
func (r resource) FormatsID() bool {
	return r.Under != nil || r.OpensRecord() || r.Has("new") && slices.ContainsFunc(r.FormReferences(), func(f resourceField) bool { return !f.Nullable })
}

// HasParent reports whether a test can fill in the reference.
func (f resourceField) HasParent() bool { return !f.Placeholder || !f.Nullable }

// Placeholders are the parents that a developer has to create in the test.
func (r resource) Placeholders() []resourceField {
	refs := r.References
	if !r.Forms() {
		return nil
	}
	if !r.Has("new") {
		refs = r.FormReferences()
	}
	return slices.DeleteFunc(slices.Clone(refs), func(f resourceField) bool { return !f.Placeholder || f.Nullable })
}

// spareInput names an input package for a second controller, since the first one's
// form has columns of its own.
func (c cli) spareInput(r resource) (string, error) {
	_, err := os.Lstat(c.path(filepath.Join(filepath.FromSlash(r.Domain), r.InputPackage(), "input.go")))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	name := inflection.Singular(r.Controller)
	if r.Shared != nil {
		name = strings.ReplaceAll(r.Shared.Dir, "/", "") + name
	}
	return strings.ToLower(name) + "form", err
}

// plans names the template for each file that the kept actions need.
func (r resource) plans(input, controller string) map[string]string {
	files := map[string]string{controller: "controller", "web/" + r.slug() + "_test.go": "test"}
	if r.Forms() {
		files[input] = "model"
	}
	for _, page := range []string{"index", "show", "new", "edit"} {
		if r.Has(page) {
			files["web/views/"+r.Pages+"/"+page+".html.grail"] = page + ".html"
		}
	}
	if len(r.Without) > 0 {
		files["web/"+r.slug()+"_test.go"] = "edit_test"
	}
	return files
}
