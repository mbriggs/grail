package web

import (
	"html/template"
	"strconv"

	"github.com/mbriggs/grail/helper"
)

const pageParam = "page"

// PageNumber reads which page of a list the address asks for, such as 2 in /posts?page=2. It's
// 1 if the address doesn't say, or says something that isn't a page.
func (c *Controller) PageNumber() int64 {
	n, err := strconv.ParseInt(c.Query.Get(pageParam), 10, 64)
	if err != nil || n < 1 {
		return 1
	}
	return n
}

// Pager is a page of a list, such as record.RowPage or record.PageNumber. Zero means that no
// page comes before or after it.
type Pager interface {
	Previous() int64
	Next() int64
}

// PageLinksOptions change the words of PageLinks and the attributes of its nav element.
type PageLinksOptions struct {
	Previous, Next string
	helper.Attrs
}

// PageLinks links to the pages before and after the one that PageNumber found, and keeps the
// rest of the address, such as a search. It writes nothing if there are neither.
//
//	{{ PageLinks(data) }}
func (h RequestHelpers) PageLinks(page Pager, options ...PageLinksOptions) (template.HTML, error) {
	o := PageLinksOptions{}
	if len(options) > 0 {
		o = options[0]
	}
	if o.Previous == "" {
		o.Previous = "Previous"
	}
	if o.Next == "" {
		o.Next = "Next"
	}
	var links []any
	for _, link := range []struct {
		to       int64
		rel, say string
	}{{page.Previous(), "prev", o.Previous}, {page.Next(), "next", o.Next}} {
		if link.to < 1 {
			continue
		}
		change := map[string]any{pageParam: link.to}
		if link.to == 1 {
			change[pageParam] = nil // The plain address is the first page.
		}
		address, err := helper.Base{}.PathWith(h.controller.Request.URL.RequestURI(), change)
		if err != nil {
			return "", err
		}
		a, err := helper.Base{}.LinkTo(link.say, address, helper.LinkOptions{Rel: link.rel})
		if err != nil {
			return "", err
		}
		links = append(links, a)
	}
	if len(links) == 0 {
		return "", nil
	}
	body, err := helper.Base{}.SafeJoin(links, " ")
	if err != nil {
		return "", err
	}
	attrs := o.WithDefaults(helper.Attrs{Aria: map[string]any{"label": "Pages"}})
	return helper.Base{}.ContentTag("nav", body, helper.TagOptions{Attrs: attrs})
}
