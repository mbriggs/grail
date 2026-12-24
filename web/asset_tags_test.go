package web_test

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/web"
)

func TestAssetTags(t *testing.T) {
	t.Parallel()
	assets := scriptAssets(t, map[string]string{"tea.png": "a", "tea,2x.png": "b", "app.css": "c", "tea.mp4": "d", "tea.woff2": "e"})
	path := func(name string) string {
		p, err := assets.Path(name)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	render := func(source string) (string, error) {
		page := web.Controller{Assets: assets}
		return assetPage(t, page, source)
	}
	for source, want := range map[string]string{
		`{{ ImageTag("tea.png", alt: "A cup", width: 40, height: 30, loading: "lazy", class: "photo") }}`: `<img src="` + path("tea.png") + `" alt="A cup" width="40" height="30" loading="lazy" class="photo">`,
		`{{ ImageTag("tea.png", alt: "A cup", size: 20) }}`:                                               `alt="A cup" width="20" height="20">`,
		`{{ JavascriptIncludeTag("tea.png", data: {id: 1}) }}`:                                            `<script type="module" src="/assets/tea.png" data-id="1"></script>`,
		`{{ ImageTag("/uploads/1", decorative: true) }}`:                                                  `<img src="/uploads/1" alt="">`,
		`{{ ImageTag("https://cdn.example/a.png", alt: "x") }}`:                                           `<img src="https://cdn.example/a.png" alt="x">`,
		`{{ ImageTag("tea.png", alt: "x", srcset: {"tea,2x.png": "2x"}, sizes: "50vw") }}`:                `srcset="` + strings.ReplaceAll(path("tea,2x.png"), ",", "%2C") + ` 2x" sizes="50vw"`,
		`{{ ImageTag("/a.png", alt: "x", srcset: {"https://cdn.example/a b.png": "1.5x"}) }}`:             `srcset="https://cdn.example/a%20b.png 1.5x"`,
		`{{ StylesheetLinkTag("app.css", media: "print") }}`:                                              `<link rel="stylesheet" href="` + path("app.css") + `" media="print">`,
		`{{ FaviconLinkTag("tea.png") }}`:                                                                 `<link rel="icon" href="` + path("tea.png") + `">`,
		`{{ PreloadLinkTag("tea.woff2", as: "font", type: "font/woff2") }}`:                               `<link rel="preload" href="` + path("tea.woff2") + `" as="font" type="font/woff2" crossorigin="anonymous">`,
		`{{ VideoTag("tea.mp4", controls: true, poster: "tea.png", width: 40, height: 30) }}`:             `<video src="` + path("tea.mp4") + `" poster="` + path("tea.png") + `" controls="controls" width="40" height="30"></video>`,
		`{{ AudioTag("/hum.mp3", controls: true, loop: true) }}`:                                          `<audio src="/hum.mp3" controls="controls" loop="loop"></audio>`,
	} {
		if got, err := render(source); err != nil || !strings.Contains(got, want) {
			t.Errorf("%s\n got %s %v\nwant %s", source, got, err, want)
		}
	}
	for _, source := range []string{
		`{{ ImageTag("tea.png") }}`, `{{ ImageTag("tea.png", alt: "x", size: 1, width: 2) }}`, `{{ JavascriptIncludeTag("missing.js") }}`, `{{ ImageTag("missing.png", alt: "x") }}`, `{{ ImageTag("javascript:x", alt: "x") }}`,
		`{{ ImageTag("//other.example/x", alt: "x") }}`, `{{ ImageTag("tea.png", alt: "x", srcset: {"missing.png": "2x"}) }}`,
		`{{ ImageTag("/a", alt: "x", srcset: {"/a": "1x, http://other.example/b 2x"}) }}`, `{{ ImageTag("/a", alt: "x", srcset: {"/a": "0w"}) }}`, `{{ ImageTag("/a", alt: "x", srcset: {"/a": "1.2.3x"}) }}`,
		`{{ StylesheetLinkTag("https://other.example/x.css") }}`, `{{ FaviconLinkTag("x") }}`, `{{ PreloadLinkTag("app.css", id: "x") }}`,
		`{{ PreloadLinkTag("missing", as: "font") }}`, `{{ VideoTag("missing") }}`, `{{ VideoTag("tea.mp4", poster: "missing") }}`, `{{ AudioTag("/a", width: 3) }}`,
	} {
		if got, err := render(source); err == nil {
			t.Error("accepted", source, got)
		}
	}
	if _, err := assetPage(t, web.Controller{}, `{{ StylesheetLinkTag("app.css") }}`); err == nil || !strings.Contains(err.Error(), "Controller.Assets") {
		t.Error(err)
	}
}

func assetPage(t *testing.T, page web.Controller, source string) (string, error) {
	t.Helper()
	views, err := web.LoadViews(fstest.MapFS{"page.html.grail": {Data: []byte(source)}}, assetView)
	if err != nil {
		t.Fatal(err)
	}
	html, err := assetView.Render(views.Snapshot(), assetController{page}, struct{}{})
	return string(html), err
}

type assetController struct{ web.Controller }

func (c assetController) Helpers() web.PageHelper { return c.Controller.Helpers() }

const assetView web.View[assetController, struct{}] = "page"
