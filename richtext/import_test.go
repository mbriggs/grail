package richtext

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestImportAttachments(t *testing.T) {
	const source = `<action-text-attachment filename="old" content-type="photo" caption="A &amp; B"></action-text-attachment><figure data-trix-attachment='{"filename":"new","contentType":"photo","caption":"original"}' data-trix-attributes='{"caption":"edited"}'><script>evil</script></figure><action-text-attachment sgid="existing" filename="forged"></action-text-attachment>`
	var calls []Attachment
	got, err := Import(source, func(a Attachment) (string, error) { calls = append(calls, a); return a.Filename + `"!`, nil })
	if err != nil || !slices.Equal(calls, []Attachment{{Filename: "old", ContentType: "photo", Caption: "A & B"}, {Filename: "new", ContentType: "photo", Caption: "edited"}}) || strings.Contains(got, "evil") {
		t.Fatal(got, calls, err)
	}
	doc, err := Scan(got, func(s string) (string, error) { return s, nil })
	if err != nil || !slices.Equal(doc.References(), []string{`old"!`, `new"!`, "existing"}) {
		t.Fatal(doc.References(), err)
	}
	for _, bad := range []string{`<figure data-trix-attachment='{"sgid":"x","sgid":"y"}'></figure>`, `<figure data-trix-attachment='{}' data-trix-attributes='no'></figure>`, `<figure data-trix-attachment=''></figure>`} {
		converted, importErr := Import(bad, func(Attachment) (string, error) { t.Fatal("imported invalid JSON"); return "", nil })
		if importErr != nil || converted != `<action-text-attachment sgid=""></action-text-attachment>` {
			t.Fatal(converted, importErr)
		}
	}
	fail := errors.New("unavailable")
	got, err = Import("partial"+source, func(Attachment) (string, error) { return "", fail })
	if got != "" || !errors.Is(err, fail) {
		t.Fatal(got, err)
	}
	if _, err := Import(source, nil); err == nil {
		t.Fatal("missing importer")
	}
}
