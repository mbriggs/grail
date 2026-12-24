package helper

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
)

// ImageOptions describe an image. Alt is required: say what the image shows, or
// set decorative: true if it adds nothing to the text around it. Size sets the
// width and height of a square.
type ImageOptions struct {
	Alt           string
	Decorative    bool
	Width, Height Number
	Size          Number
	Loading       string
	Decoding      string
	Srcset        map[string]any
	Sizes         string
	Attrs
}

// ImageTag shows an image from a path such as /assets/logo.svg, or from an HTTPS
// URL, which mail needs. On a page it also accepts an asset's name.
func (Base) ImageTag(src string, options ...ImageOptions) (template.HTML, error) {
	o := first(options)
	if o.Alt == "" && !o.Decorative {
		return "", errors.New("helper: ImageTag needs alt: or decorative: true")
	}
	if err := checkImage(src); err != nil {
		return "", err
	}
	if o.Size != nil {
		if o.Width != nil || o.Height != nil {
			return "", errors.New("helper: use size: or a width: and height: pair, not both")
		}
		o.Width, o.Height = o.Size, o.Size
	}
	set, err := srcset(o.Srcset)
	if err != nil {
		return "", err
	}
	width, height, err := dimensions(o)
	if err != nil {
		return "", err
	}
	own := []string{"src", src, "alt", o.Alt}
	for _, pair := range [][2]string{{"width", width}, {"height", height}, {"srcset", set}, {"sizes", o.Sizes}, {"loading", o.Loading}, {"decoding", o.Decoding}} {
		if pair[1] != "" {
			own = append(own, pair[0], pair[1])
		}
	}
	return Element("img", "", o.Attrs, own...)
}

func dimensions(o ImageOptions) (width, height string, err error) {
	if width, err = pixels(o.Width); err != nil {
		return "", "", err
	}
	height, err = pixels(o.Height)
	return width, height, err
}

// pixels leaves out an unknown size, which a database often stores as 0.
func pixels(n Number) (string, error) {
	text := Text(n)
	if text == "" {
		return "", nil
	}
	size, err := strconv.ParseUint(text, 10, 31)
	if err != nil {
		return "", fmt.Errorf("helper: %q is not a number of pixels", text)
	}
	if size == 0 {
		return "", nil
	}
	return text, nil
}

func checkImage(src string) error {
	parsed, err := url.Parse(src)
	secure := err == nil && parsed.Scheme == "https" && parsed.Host != "" && parsed.User == nil
	if !secure && (!strings.HasPrefix(src, "/") || !localURL(src)) {
		return fmt.Errorf("helper: image %q is not a path starting with / or an HTTPS URL", src)
	}
	return nil
}

// A space or comma would end the URL, and a size could smuggle in another one.
var (
	srcsetSize = regexp.MustCompile(`^(\d+w|(\d+(\.\d+)?|\.\d+)x)$`)
	srcsetURL  = strings.NewReplacer(",", "%2C", " ", "%20", "\t", "%09", "\n", "%0A", "\f", "%0C", "\r", "%0D")
)

func srcset(sources map[string]any) (string, error) {
	var list []string
	for _, src := range slices.Sorted(maps.Keys(sources)) {
		if err := checkImage(src); err != nil {
			return "", err
		}
		size := Text(sources[src])
		if !srcsetSize.MatchString(size) || !strings.ContainsAny(size, "123456789") {
			return "", fmt.Errorf("helper: srcset: %q is not a width such as 640w or a density such as 2x", size)
		}
		list = append(list, srcsetURL.Replace(src)+" "+size)
	}
	return strings.Join(list, ", "), nil
}
