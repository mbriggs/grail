package richtext

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestGallery(t *testing.T) {
	policy := LinkPolicy{LocalPaths: true}
	const first = `<figure data-trix-attachment='{"sgid":"temp","url":"spoof","filename":"spoof","content":"spoof"}' data-trix-attributes='{"caption":"Tea & <mint>","presentation":"gallery"}'><figcaption>spoof</figcaption></figure>`
	for _, inner := range []string{
		strings.Repeat("<div>", 99) + first + strings.Repeat("</div>", 99),
		"<div>" + strings.Repeat("<b>", 100) + "text" + strings.Repeat("</b>", 100) + "<div>" + first + "</div></div>",
	} {
		if _, parseErr := policy.ParseGallery(inner); parseErr == nil {
			t.Error("accepted gallery too deep to display")
		}
	}
	second, err := GalleryFigure("withdrawn", "Private")
	if err != nil {
		t.Fatal(err)
	}
	last, err := GalleryFigure("temp", " ")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := policy.ParseGallery(`<div onclick="spoof"><a href="/list">Before</a><script>spoof</script></div><blockquote><div>` + first + "\t\n" + second + last + `</div></blockquote><div>After</div>`)
	if err != nil {
		t.Fatal(err)
	}
	tokens := doc.Tokens()
	if !slices.Equal(tokens, []string{"temp", "withdrawn"}) {
		t.Fatal("expected distinct references in document order")
	}
	tokens[0] = "changed"
	saved, err := doc.ReplaceTokens(map[string]string{"temp": "signed", "signed": "other"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(saved.Tokens(), []string{"signed", "withdrawn"}) || doc.Tokens()[0] != "temp" {
		t.Fatal("replacement should update duplicates once and leave original unchanged")
	}
	if strings.Contains(fmt.Sprintf("%v %#v", saved, saved), "signed") {
		t.Fatal("reference in logged document")
	}
	verify := func(draft Gallery) VerifiedGallery {
		t.Helper()
		got, verifyErr := draft.Verify(func(token string) (string, error) { return "id:" + token, nil })
		if verifyErr != nil {
			t.Fatal(verifyErr)
		}
		return got
	}
	t.Run("references", func(t *testing.T) { checkGalleryReferences(t, saved) })
	stored, err := verify(saved).Stored()
	if err != nil || strings.Contains(stored, "spoof") || strings.Count(stored, "signed") != 2 || !strings.Contains(stored, `href="/list"`) {
		t.Fatalf("stored markup: %s, %v", stored, err)
	}
	draft, err := policy.ParseGallery(stored)
	if err != nil {
		t.Fatal(err)
	}
	parsed := verify(draft)
	roundTrip, err := parsed.Stored()
	if err != nil || roundTrip != stored {
		t.Fatalf("unstable gallery: %s, %v", roundTrip, err)
	}
	previews := map[string]Preview{
		"id:signed": {URL: "/files/42", Filename: `Photo "é" <img>`, Media: "image/png"},
		"withdrawn": {URL: "/files/wrong"},
	}
	editor, err := parsed.Editor(previews)
	if err != nil || strings.Count(editor, "/files/42") != 2 || strings.Contains(editor, "Private") || strings.Contains(editor, "withdrawn") {
		t.Fatalf("editor: %s, %v", editor, err)
	}
	reopened, err := policy.ParseGallery(editor)
	if err != nil {
		t.Fatal(err)
	}
	clean, err := verify(reopened).Stored()
	if err != nil || strings.Contains(clean, "/files/") || strings.Contains(clean, "Photo") || strings.Contains(clean, "image/png") {
		t.Fatalf("saved preview data: %s, %v", clean, err)
	}
	display, err := parsed.Display(previews)
	if err != nil {
		t.Fatal(err)
	}
	body := string(display.HTML)
	if strings.Count(body, `<img src="/files/42"`) != 2 || !strings.Contains(body, `Tea &amp; &lt;mint&gt;`) || !strings.Contains(display.Text, "Tea & <mint>") || !strings.Contains(display.Text, `Photo "é" <img>`) {
		t.Fatalf("display: %#v", display)
	}
	for _, bad := range []string{"signed", "withdrawn", "spoof", "<mint>", "<img>", "Private"} {
		if strings.Contains(body, bad) {
			t.Fatalf("display leaked %q: %s", bad, body)
		}
	}
	hidden, err := parsed.Display(nil)
	if err != nil || string(hidden.HTML) != `<div><a href="/list">Before</a></div><div>After</div>` || strings.Contains(hidden.Text, "Tea") {
		t.Fatalf("all revoked: %#v, %v", hidden, err)
	}
}

func checkGalleryReferences(t *testing.T, draft Gallery) {
	t.Helper()
	var checked []string
	verified, err := draft.Verify(func(token string) (string, error) {
		checked = append(checked, token)
		return "id:" + token, nil
	})
	if err != nil || !slices.Equal(checked, []string{"signed", "withdrawn"}) {
		t.Fatalf("verification order %v, %v", checked, err)
	}
	ids := verified.References()
	if !slices.Equal(ids, []string{"id:signed", "id:withdrawn"}) {
		t.Fatal(ids)
	}
	ids[0] = "changed"
	if verified.References()[0] != "id:signed" || strings.Contains(fmt.Sprintf("%v %#v", verified, verified), "signed") {
		t.Fatal("exposed the original reference")
	}
	same, err := draft.Verify(func(string) (string, error) { return "id:42", nil })
	if err != nil || !slices.Equal(same.References(), []string{"id:42"}) {
		t.Fatal("multiple tokens for one photo should need a single lookup")
	}
	for _, reject := range []func(string) (string, error){
		nil,
		func(string) (string, error) { return "", nil },
		func(token string) (string, error) {
			if token == "withdrawn" {
				return "partial", errors.New("unrecognized token")
			}
			return token, nil
		},
	} {
		if result, err := draft.Verify(reject); !errors.Is(err, ErrGallery) || len(result.References()) != 0 {
			t.Fatalf("expected complete rejection, got %v, %v", result, err)
		}
	}
}

func TestGalleryLimits(t *testing.T) {
	p := LinkPolicy{Mailto: true}
	f, err := GalleryFigure("one", strings.Repeat("é", 512))
	if err != nil {
		t.Fatal(err)
	}
	group := "<div>" + f + "</div>"
	doc, err := p.ParseGallery(strings.Repeat(group, 32))
	if err != nil || len(doc.Tokens()) != 1 {
		t.Fatalf("allowed maximum: %v", err)
	}
	for _, source := range []string{
		strings.Repeat(" ", GalleryEditorLimit+1), "\xff", "\x00", f, strings.Repeat(group, 33), "<div>" + strings.Repeat(f, 33) + "</div>",
		strings.Repeat("<blockquote>", 101) + group + strings.Repeat("</blockquote>", 101),
		"<div>text" + f + "</div>", "<a>" + group + "</a>", "<div><figure></figure></div>",
		strings.Replace(group, "data-trix-attachment=\"", "data-trix-attachment=\"?", 1),
		strings.Replace(group, "data-trix-attributes=\"", "data-trix-attributes=\"?", 1),
		strings.Replace(group, "gallery", "inline", 1),
	} {
		if _, err := p.ParseGallery(source); !errors.Is(err, ErrGallery) {
			t.Fatalf("accepted malformed document (%d bytes): %v", len(source), err)
		}
	}
	for _, bad := range []string{"", "\x00", "\xff", strings.Repeat("x", GalleryEditorLimit+1)} {
		if _, err := GalleryFigure(bad, ""); !errors.Is(err, ErrGallery) {
			t.Fatalf("accepted invalid token: %v", err)
		}
		if _, err := doc.ReplaceTokens(map[string]string{"one": bad}); !errors.Is(err, ErrGallery) {
			t.Fatalf("accepted invalid replacement: %v", err)
		}
	}
	for _, bad := range []string{"\x00", "\xff", strings.Repeat("x", 1025)} {
		if _, err := GalleryFigure("one", bad); !errors.Is(err, ErrGallery) {
			t.Fatalf("accepted invalid caption: %v", err)
		}
	}
	verified, verifyErr := doc.Verify(func(token string) (string, error) { return token, nil })
	if verifyErr != nil {
		t.Fatal(verifyErr)
	}
	for _, url := range []string{"", "/disabled", "//site", "mailto:a@example.org", "javascript:alert(1)", "https://user@site/"} {
		previews := map[string]Preview{"one": {URL: url}}
		if _, err := verified.Editor(previews); !errors.Is(err, ErrGallery) {
			t.Fatalf("accepted preview URL %q: %v", url, err)
		}
		if _, err := verified.Display(previews); !errors.Is(err, ErrGallery) {
			t.Fatalf("displayed preview URL %q: %v", url, err)
		}
	}
}
