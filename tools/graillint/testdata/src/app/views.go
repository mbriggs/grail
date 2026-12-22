package app

import "github.com/mbriggs/grail/web"

func (*Page) Index() string { return "" }

func pages() web.Methods[*Page] {
	loaded := web.Page("loaded", (*Page).Index)
	missing := web.Page("missing", (*Page).Index) // want "unloaded-view"
	web.LoadViews(loaded)
	return web.Methods[*Page]{Show: loaded.Run, Custom: web.Custom[*Page]{"Missing": missing.Run}}
}
