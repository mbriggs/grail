package main

import (
	"errors"
	"go/token"
	"slices"
	"strings"

	"github.com/jinzhu/inflection"
	"github.com/mbriggs/grail/internal/naming"
	"github.com/mbriggs/grail/recordgen"
)

// scaffoldArgs takes --under PARENT from any position. The parent becomes the
// first field, so its column, index and checks match an ordinary reference.
func scaffoldArgs(args []string) (name, parent string, fields []string, err error) {
	if i := slices.IndexFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "--under=") }); i >= 0 {
		args = slices.Replace(slices.Clone(args), i, i+1, "--under", strings.TrimPrefix(args[i], "--under="))
	}
	if i := slices.Index(args, "--under"); i >= 0 {
		if i+1 == len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "-") {
			return "", "", nil, errors.New("--under needs a parent, such as --under product")
		}
		parent = inflection.Singular(naming.Snake(args[i+1]))
		args = slices.Delete(slices.Clone(args), i, i+2)
	}
	if len(args) == 0 {
		return "", "", nil, errors.New("missing resource name")
	}
	name, fields = args[0], args[1:]
	if parent != "" {
		fields = slices.Insert(slices.Clone(fields), 0, parent+":references")
	}
	return name, parent, fields, nil
}

// bind takes the parent out of the form, since it comes from the URL.
func (r *resource) bind(parent string, args []string, cfg packages) error {
	if err := r.bindFields(args, cfg); err != nil || parent == "" {
		return err
	}
	if len(r.Fields) < 2 {
		return errors.New("expected an editable field besides the parent")
	}
	r.Under, r.Fields = &r.Fields[0], r.Fields[1:]
	return nil
}

// FormReferences lists the parents that a visitor chooses in the form.
func (r resource) FormReferences() []resourceField {
	if r.Under != nil {
		return r.References[1:]
	}
	return r.References
}

func (r resource) ParentScope() string { return strings.TrimSuffix(r.Under.Column, "_id") }
func (r resource) ParentTable() string { return inflection.Plural(r.ParentScope()) }
func (r resource) ParentModel() string { return recordgen.GoName(r.ParentScope()) }
func (r resource) ParentLabel() string { return strings.ReplaceAll(r.ParentScope(), "_", " ") }

func (r resource) ParentPackage() string {
	pkg, _, _ := strings.Cut(r.Under.Parent, ".")
	return pkg
}

// ParentField names the loaded parent on the controller. It is private, so it
// cannot hide a method that the controller inherits, such as Request.
func (r resource) ParentField() string {
	model := r.ParentModel()
	name := strings.ToLower(model[:1]) + model[1:]
	switch name {
	case "find", "save", "scope":
		return name + "Record"
	}
	if token.IsKeyword(name) {
		return name + "Record"
	}
	return name
}
