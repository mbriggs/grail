package web

import (
	"errors"
	"fmt"
	"html/template"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/helper"
)

// AssetPath gives the fingerprinted URL of a file in web/assets.
func (h RequestHelpers) AssetPath(name string) (string, error) {
	if h.controller.Assets == nil {
		return "", errors.New("web: set Controller.Assets to use asset helpers")
	}
	return h.controller.Assets.Path(name)
}

// source accepts an asset name, a path such as an upload's, or an HTTPS URL.
func (h RequestHelpers) source(name string) (string, error) {
	if LocalPath(name) {
		return name, nil
	}
	if parsed, err := url.Parse(name); err == nil && parsed.Scheme == "https" && parsed.Host != "" && parsed.User == nil {
		return name, nil
	}
	return h.AssetPath(name)
}

// ImageOptions describe an image. Alt is required: say what the image shows, or
// set decorative: true if it adds nothing to the text around it.
type ImageOptions struct {
	Alt           string
	Decorative    bool
	Width, Height int
	Loading       string
	Decoding      string
	Srcset        map[string]any
	Sizes         string
	helper.Attrs
}

// ImageTag shows an image from web/assets, a local path or an HTTPS URL. Srcset
// maps each source to its width or density, as in srcset: {"tea-2x.png": "2x"}.
func (h RequestHelpers) ImageTag(name string, options ...ImageOptions) (template.HTML, error) {
	o := option(options)
	if o.Alt == "" && !o.Decorative {
		return "", errors.New("web: ImageTag needs alt: or decorative: true")
	}
	src, err := h.source(name)
	if err != nil {
		return "", err
	}
	own := []string{"src", src, "alt", o.Alt}
	for _, size := range []struct {
		name  string
		value int
	}{{"width", o.Width}, {"height", o.Height}} {
		if size.value > 0 {
			own = append(own, size.name, strconv.Itoa(size.value))
		}
	}
	set, err := h.srcset(o.Srcset)
	if err != nil {
		return "", err
	}
	own = appendPresent(own, "srcset", set, "sizes", o.Sizes, "loading", o.Loading, "decoding", o.Decoding)
	return helper.Element("img", "", o.Attrs, own...)
}

func appendPresent(own []string, pairs ...string) []string {
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			own = append(own, pairs[i], pairs[i+1])
		}
	}
	return own
}

// A space or comma would end the URL, and a size could smuggle in another one.
var (
	srcsetSize = regexp.MustCompile(`^(\d+w|(\d+(\.\d+)?|\.\d+)x)$`)
	srcsetURL  = strings.NewReplacer(",", "%2C", " ", "%20", "\t", "%09", "\n", "%0A", "\f", "%0C", "\r", "%0D")
)

func (h RequestHelpers) srcset(sources map[string]any) (string, error) {
	var list []string
	for _, name := range slices.Sorted(maps.Keys(sources)) {
		src, err := h.source(name)
		if err != nil {
			return "", err
		}
		size := helper.Text(sources[name])
		if !srcsetSize.MatchString(size) || !strings.ContainsAny(size, "123456789") {
			return "", fmt.Errorf("web: srcset: %q is not a width such as 640w or a density such as 2x", size)
		}
		list = append(list, srcsetURL.Replace(src)+" "+size)
	}
	return strings.Join(list, ", "), nil
}

// StylesheetOptions limit when a stylesheet applies.
type StylesheetOptions struct {
	Media string
	helper.Attrs
}

// StylesheetLinkTag loads a stylesheet from web/assets.
func (h RequestHelpers) StylesheetLinkTag(name string, options ...StylesheetOptions) (template.HTML, error) {
	o := option(options)
	src, err := h.AssetPath(name)
	if err != nil {
		return "", err
	}
	return helper.Element("link", "", o.Attrs, appendPresent([]string{"rel", "stylesheet", "href", src}, "media", o.Media)...)
}

// FaviconLinkTag names the page's icon.
func (h RequestHelpers) FaviconLinkTag(name string, options ...helper.TagOptions) (template.HTML, error) {
	src, err := h.AssetPath(name)
	if err != nil {
		return "", err
	}
	return helper.Element("link", "", option(options).Attrs, "rel", "icon", "href", src)
}

// PreloadOptions describe a file the page will need. As is font, image, script
// or style.
type PreloadOptions struct {
	As, Type string
	helper.Attrs
}

// PreloadLinkTag starts loading an asset early, such as a font that a stylesheet
// names.
func (h RequestHelpers) PreloadLinkTag(name string, options PreloadOptions) (template.HTML, error) {
	if options.As == "" {
		return "", errors.New("web: PreloadLinkTag needs as: to name the kind of file")
	}
	src, err := h.AssetPath(name)
	if err != nil {
		return "", err
	}
	own := appendPresent([]string{"rel", "preload", "href", src, "as", options.As}, "type", options.Type)
	if options.As == "font" {
		// Browsers fetch fonts without credentials and ignore any other preload.
		own = append(own, "crossorigin", "anonymous")
	}
	return helper.Element("link", "", options.Attrs, own...)
}

// MediaOptions control a player. Poster is a video's first picture.
type MediaOptions struct {
	Controls, Loop, Muted, Autoplay, Playsinline bool
	Preload, Poster                              string
	Width, Height                                int
	helper.Attrs
}

// VideoTag plays a file from web/assets, a local path or an HTTPS URL.
func (h RequestHelpers) VideoTag(name string, options ...MediaOptions) (template.HTML, error) {
	return h.media("video", name, option(options))
}

// AudioTag plays a sound. Without controls: true a visitor cannot start it.
func (h RequestHelpers) AudioTag(name string, options ...MediaOptions) (template.HTML, error) {
	o := option(options)
	if o.Poster != "" || o.Width != 0 || o.Height != 0 || o.Playsinline {
		return "", errors.New("web: AudioTag has no picture")
	}
	return h.media("audio", name, o)
}

func (h RequestHelpers) media(kind, name string, o MediaOptions) (template.HTML, error) {
	src, err := h.source(name)
	if err != nil {
		return "", err
	}
	own := []string{"src", src}
	if o.Poster != "" {
		if o.Poster, err = h.source(o.Poster); err != nil {
			return "", err
		}
	}
	own = appendPresent(own, "poster", o.Poster, "preload", o.Preload)
	for _, flag := range []struct {
		name string
		on   bool
	}{{"controls", o.Controls}, {"loop", o.Loop}, {"muted", o.Muted}, {"autoplay", o.Autoplay}, {"playsinline", o.Playsinline}} {
		if flag.on {
			own = append(own, flag.name, flag.name)
		}
	}
	if o.Width > 0 {
		own = append(own, "width", strconv.Itoa(o.Width))
	}
	if o.Height > 0 {
		own = append(own, "height", strconv.Itoa(o.Height))
	}
	return helper.Element(kind, "", o.Attrs, own...)
}
