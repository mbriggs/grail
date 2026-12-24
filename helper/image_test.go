package helper

import "testing"

func TestImageDimensions(t *testing.T) {
	rows := int64(40)
	got, err := Base{}.ImageTag("/a.png", ImageOptions{Decorative: true, Width: &rows, Height: int32(0)})
	if err != nil || got != `<img src="/a.png" alt="" width="40">` {
		t.Error(got, err)
	}
	for _, bad := range []Number{-1, 1.5, "1px"} {
		if _, err := (Base{}).ImageTag("/a.png", ImageOptions{Decorative: true, Width: bad}); err == nil {
			t.Errorf("accepted a width of %v", bad)
		}
	}
}

// Mail and broadcasts have no asset manifest, so a bare name is a mistake there.
func TestImageWithoutRequest(t *testing.T) {
	for src, want := range map[string]string{
		"/assets/tea.svg":             `<img src="/assets/tea.svg" alt="" width="20" height="20">`,
		"https://shop.example/a?b&c":  `<img src="https://shop.example/a?b&amp;c" alt="" width="20" height="20">`,
		"tea.svg":                     "",
		"//other.example/tea.svg":     "",
		"http://shop.example/tea.svg": "",
		"javascript:alert(1)":         "",
	} {
		got, err := Base{}.ImageTag(src, ImageOptions{Decorative: true, Size: 20})
		if string(got) != want || (err == nil) != (want != "") {
			t.Errorf("%s: %s %v", src, got, err)
		}
	}
}
