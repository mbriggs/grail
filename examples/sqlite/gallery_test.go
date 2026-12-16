package sqlite

import (
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/signed"
)

func TestProductGallery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a, b := photoShop(t)
	refs, err := signed.New[string]("catalog.gallery", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	g := Gallery{Photos: a, References: refs, Visible: func(int64) bool { return true }}
	original := a.upload(t, 32)
	original.Filename = "tea.png"
	a.attach(t, 1, original)
	a.attach(t, 2, original)
	figure := func(id int64, caption string) string {
		t.Helper()
		row, err := inventory.ProductPhotos.Find(ctx, a.DB, id)
		if err != nil {
			t.Fatal(err)
		}
		markup, err := g.Figure(row, caption)
		if err != nil {
			t.Fatal(err)
		}
		return markup
	}
	one, two, again := figure(1, "<b>one</b>"), figure(2, " "), figure(1, "again")
	source := "<div>" + one + two + again + "</div>"
	save := func(version int64, body string, want error) {
		t.Helper()
		if err := g.Save(ctx, 1, version, body); !errors.Is(err, want) {
			t.Fatal(err, want)
		}
	}
	check := func(version int64, want string) {
		t.Helper()
		row, err := inventory.Products.Find(ctx, b.DB, 1)
		if err != nil || row.LockVersion != version {
			t.Fatal(row, err)
		}
		view, err := g.Render(ctx, row.Gallery)
		if err != nil || view.Text != want || strings.Contains(string(view.HTML), "<b>") || strings.Contains(string(view.HTML), "sgid") {
			t.Fatal(view, err)
		}
	}
	for _, bad := range []string{
		"<div>text" + one + "</div>", "<div>" + strings.Repeat(one, 33) + "</div>",
		"<div>" + strings.Replace(one, "sgid", "SGID", 1) + "</div>",
		"<div>" + strings.Replace(one, "gallery", "list", 1) + "</div>",
		"<div>" + strings.Replace(one, "data-trix-attributes=", "data-trix-attributes='{}' ignored=", 1) + "</div>",
		"<div>" + strings.Replace(one, "data-trix-attachment=", "data-trix-attachment='{}' ignored=", 1) + "</div>",
		"<div>" + strings.Replace(one, "data-trix-attachment=", "data-trix-attachment='{\"sgid\":\"bad\"}' ignored=", 1) + "</div>",
		strings.Repeat(" ", (128<<10)+1), "<div>\xff</div>", "<div>\x00</div>",
	} {
		save(0, bad, errGallery)
	}
	check(0, "")
	source = strings.Replace(source, "</figure>", "<figcaption>spoof</figcaption></figure>", 1)
	save(0, source, nil)
	check(1, "[<b>one</b>][tea.png][again]")
	reordered := "<div>" + again + two + "</div>"
	save(1, reordered, nil)
	save(1, source, record.ErrStale)
	check(2, "[again][tea.png]")
	g.Visible = func(id int64) bool { return id == 2 }
	check(2, "[tea.png]")
	if edit, err := g.Edit(ctx, reordered); err != nil || edit != "<div>"+two+"</div>" {
		t.Fatal(edit, err)
	}
	save(2, source, record.ErrStale)
	g.Visible = func(int64) bool { return true }
	b.attach(t, 1, original)
	save(2, reordered, record.ErrStale)
	check(2, "[tea.png]")
	save(2, "<div>"+two+"</div>", nil)
	check(3, "[tea.png]")
	save(3, "", nil)
	check(4, "")
}

func TestRailsProductGallery(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	ctx := t.Context()
	a, _ := photoShop(t)
	refs, err := signed.New[string]("catalog.gallery", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	g := Gallery{Photos: a, References: refs, Visible: func(int64) bool { return true }}
	photo := a.upload(t, 32)
	photo.Filename = "tea.png"
	a.attach(t, 1, photo)
	a.attach(t, 2, photo)
	var figures []string
	for i, caption := range []string{"removed", " ", "茶 & <cake>"} {
		row, err := inventory.ProductPhotos.Find(ctx, a.DB, int64(i%2+1))
		if err != nil {
			t.Fatal(err)
		}
		figure, err := g.Figure(row, caption)
		if err != nil {
			t.Fatal(err)
		}
		figures = append(figures, figure)
	}
	cmd := exec.CommandContext(ctx, "ruby", "-I"+root+"/activesupport/lib", "-I"+root+"/actiontext/lib", "-I"+root+"/activemodel/lib", "testdata/gallery.rb")
	cmd.Stdin = strings.NewReader("<div>" + strings.Join(figures, "") + "</div>")
	out, err := cmd.CombinedOutput()
	var ruby [2]string
	if err != nil || json.Unmarshal(out, &ruby) != nil {
		t.Fatalf("%s: %v", out, err)
	}
	if err := g.Save(ctx, 1, 0, ruby[0]); err != nil {
		t.Fatal(err)
	}
	row, err := inventory.Products.Find(ctx, a.DB, 1)
	if err != nil {
		t.Fatal(err)
	}
	editor, err := g.Edit(ctx, row.Gallery)
	if err != nil || editor != "<div>"+figures[2]+figures[1]+"</div>" {
		t.Fatal(editor, err)
	}
	shown, err := g.Render(ctx, row.Gallery)
	if err != nil || shown.Text != ruby[1] || shown.Text != "[茶 & <cake>][tea.png]" {
		t.Fatal(shown, ruby[1], err)
	}
}
