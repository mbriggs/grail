// Package shop declares views whose names say whether an application with them starts.
package shop

import (
	"context"
	"embed"
	"net/http"
	"time"

	"github.com/mbriggs/grail/web"
)

//go:embed all:views
var Files embed.FS

type Controller struct {
	web.Controller
	web.Paths
}

type Kind string

type Size struct{ Width, Height int }

type Base struct{ Code *string }

type Item struct {
	Base
	Slug   *string
	Name   string
	Kind   Kind
	Count  int64
	Price  float64
	Tags   []string
	Size   Size
	Made   time.Time
	Any    any
	Hidden bool
}

func (Item) Label() (string, error) { return "", nil }
func (Item) Owner() *Item           { return nil }

type Page struct {
	Item  Item
	Items []Item
	Pair  [2]Kind
	Limit int
}

const (
	Good       web.View[*Controller, Page]    = "items/good.html.grail"
	BadText    web.View[*Controller, Page]    = "items/bad_text"
	BadLoop    web.View[*Controller, *Page]   = "items/bad_loop.html.grail"
	BadIndex   web.View[*Controller, Page]    = "items/bad_index.html.grail"
	BadPartial web.View[*Controller, Page]    = "items/bad_partial.html.grail"
	BadElse    web.View[*Controller, Page]    = "items/bad_else.html.grail"
	BadTypes   web.View[*Controller, Page]    = "items/bad_types.html.grail"
	BadOrder   web.View[*Controller, Page]    = "items/bad_order.html.grail"
	BadTime    web.View[*Controller, Page]    = "items/bad_time.html.grail"
	BadNil     web.View[*Controller, Page]    = "items/bad_nil.html.grail"
	BadAny     web.View[*Controller, Page]    = "items/bad_any.html.grail"
	BadMethod  web.View[*Controller, Page]    = "items/bad_method.html.grail"
	BadNested  web.View[*Controller, Page]    = "items/bad_nested.html.grail"
	BadJoin    web.View[*Controller, Page]    = "items/bad_join.html.grail"
	BadTruth   web.View[*Controller, Page]    = "items/bad_truth.html.grail"
	BadNot     web.View[*Controller, Page]    = "items/bad_not.html.grail"
	BadRoot    web.View[*Controller, *string] = "items/bad_root.html.grail"
)

// BadPage has its types in the action.
var BadPage = web.Page("items/bad_page", (*Controller).Show)

// BadForms has its pages in a directory.
var BadForms = web.FormPages("items/bad", find, fields)

type input struct{ Name string }

func find(*Controller, context.Context, int64) (Item, error) { return Item{}, nil }

func fields(web.FormTarget, Item, *http.Request) (web.Form[Item], input) {
	return web.Form[Item]{}, input{}
}

func (*Controller) Show(context.Context) (Page, error) { return Page{}, nil }

var Views = map[string]web.ViewBinding{
	"good": Good, "bad_text": BadText, "bad_loop": BadLoop, "bad_index": BadIndex, "bad_partial": BadPartial, "bad_else": BadElse,
	"bad_types": BadTypes, "bad_order": BadOrder, "bad_time": BadTime, "bad_nil": BadNil, "bad_any": BadAny,
	"bad_method": BadMethod, "bad_nested": BadNested, "bad_root": BadRoot, "bad_page": BadPage,
	"bad_join": BadJoin, "bad_truth": BadTruth, "bad_not": BadNot,
	"bad/new": BadForms.New, "bad/edit": BadForms.Edit,
}
