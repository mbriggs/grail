package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mbriggs/grail/internal/lint"
)

func TestLintUniqueMessage(t *testing.T) {
	t.Parallel()
	const start = `package inventory

import (
	"context"
	"errors"

	"github.com/mbriggs/grail/model"
	"github.com/mbriggs/grail/record"
)

var _, _ = errors.New, model.Errors[Category]{}

type uniqueInput struct {
	Name string ` + "`form:\"name\"`" + `
	Plain string
	Title string ` + "`form:\"title\"`" + `
}

`
	const save = `func (in uniqueInput) Save(ctx context.Context, db record.DB) (Category, error) {
	row := Categories.New()
	row.Name = in.Name
	return Categories.Save(ctx, db, row)
}
`
	path, err := filepath.Abs("../../examples/sqlite/inventory/unique_probe.go")
	if err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		code string
		want bool
	}{
		"no message": {save, true},
		"trimmed":    {strings.Replace(save, "= in.Name", "= string([]byte(in.Name))", 1), true},
		"a message": {save + `func taken(err error) bool { return Categories.IsUniqueConflict(err, Categories.Name) }
`, false},
		"another table's message": {save + `func taken(err error) bool { return ProductPhotos.IsUniqueConflict(err, ProductPhotos.AccessToken) }
`, true},
		"a column in a variable": {save + `func taken(err error) bool { name := Categories.Name; return Categories.IsUniqueConflict(err, name) }
`, false},
		"the index by name": {save + `func taken(err error) bool { return err.Error() == "sqlite_autoindex_categories_1" }
`, false},
		"ignored":                 {strings.Replace(save, "	row.Name", "	//grail:ignore unique-message The importer never repeats one.\n	row.Name", 1), false},
		"without a form":          {strings.Replace(save, "in.Name", "in.Plain", 1), false},
		"without a save":          {strings.Replace(save, "return Categories.Save(ctx, db, row)", "return row, nil", 1), false},
		"a plain column":          {strings.NewReplacer("Categories.", "Products.", "Category,", "Product,").Replace(save), false},
		"made from another field": {strings.Replace(save, "row.Name = in.Name", "row.Name = in.Title", 1), false},
		"another Save": {strings.Replace(save, "Categories.Save(", "other.Save(", 1) + `var other wrapper
type wrapper struct{}
func (wrapper) Save(context.Context, record.DB, Category) (Category, error) { return Category{}, nil }
`, false},
		"another receiver": {strings.Replace(save, "row.Name = in.Name", "in.Plain = in.Name", 1), false},
	} {
		data := []byte(start + tt.code)
		err := lintGo([]lint.Source{{Path: "unique_probe.go", Filename: path, Data: data}}, map[string][]byte{path: data})
		found := err != nil && strings.Contains(err.Error(), "[unique-message] two rows can't have the same name") && strings.Contains(err.Error(), "when Categories.IsUniqueConflict(err, Categories.Name)")
		if found != tt.want || err != nil && !tt.want {
			t.Errorf("%s: %v", name, err)
		}
	}
}
