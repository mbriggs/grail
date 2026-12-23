package web

import (
	"errors"
	"html/template"
	"net/http"
	"strings"

	"github.com/mbriggs/grail/helper"
)

// StreamSource is an audience that a page can subscribe to, such as
// turbo.Audience.
type StreamSource interface {
	SignedStream() (channel, signedName string, err error)
}

// StreamOptions name a frame to fetch again whenever the page connects. A page
// can miss changes between its first render and its subscription, or while it is
// offline. Without refresh:, those stay missing until the next full load.
//
// The frame loads from the page's own URL. After a rejected form that URL may
// have no page, so name one with refresh_path: or skip the refresh there.
type StreamOptions struct {
	Refresh     string
	RefreshPath string
	helper.Attrs
}

// TurboStreamFrom subscribes the page to live changes. The Turbo client applies
// them, so a feature needs no script of its own.
func (h RequestHelpers) TurboStreamFrom(source StreamSource, options ...StreamOptions) (template.HTML, error) {
	if source == nil {
		return "", errors.New("web: TurboStreamFrom needs a stream")
	}
	channel, name, err := source.SignedStream()
	if err != nil {
		return "", err
	}
	o := option(options)
	if strings.ContainsAny(o.Refresh, "# \t\n\f\r") {
		return "", errors.New("web: refresh: takes the ID of a frame")
	}
	if o.RefreshPath != "" && !LocalPath(o.RefreshPath) {
		return "", errors.New("web: refresh_path: takes a path in this application")
	}
	own := []string{"channel", channel, "signed-stream-name", name}
	r := h.controller.Request
	shown := r != nil && (r.Method == http.MethodGet || r.Method == http.MethodHead)
	if o.Refresh != "" && (shown || o.RefreshPath != "") {
		own = append(own, "data-refresh", o.Refresh)
		if o.RefreshPath != "" {
			own = append(own, "data-refresh-path", o.RefreshPath)
		}
	}
	return helper.Element("turbo-cable-stream-source", "", o.Attrs, own...)
}
