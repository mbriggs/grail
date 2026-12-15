package web

import (
	"context"
	"html/template"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"golang.org/x/net/html"
	"grail/examples/campfire/chat"
	"grail/record"
	"grail/signed"
	"grail/web"
)

var shortcode = regexp.MustCompile(`:[a-z0-9_+-]+:`)

type emojiImages map[string]int64

// Resolve a whole page in one statement, without loading the image data.
func imagesFor(ctx context.Context, db record.DB, messages []chat.Message) (emojiImages, error) {
	seen := make(map[string]bool)
	var names []string
	collect := func(text string) {
		if !strings.Contains(text, ":") {
			return
		}
		for _, code := range shortcode.FindAllString(text, -1) {
			if len(code) <= 16 && !seen[code] {
				seen[code] = true
				names = append(names, code[1:len(code)-1])
			}
		}
	}
	for i := range messages {
		m := &messages[i]
		collect(m.Body)
		collect(m.BodyHtml)
		for _, b := range m.Boosts {
			collect(b.Content)
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	rows, err := db.Query(ctx, "SELECT name, id FROM custom_emojis WHERE name = ANY($1)", names)
	if err != nil {
		return nil, err
	}
	images := emojiImages{}
	var name string
	var id int64
	_, err = pgx.ForEachRow(rows, []any{&name, &id}, func() error {
		images[":"+name+":"] = id
		return nil
	})
	return images, err
}

func (p *conversation) prepareBodies(ctx context.Context, db record.DB, links *signed.Verifier[string]) error {
	var err error
	p.Images, err = imagesFor(ctx, db, p.Messages)
	if err != nil {
		return err
	}
	p.inline, err = inlineBodies(ctx, db, links, p.Messages, &p.Images)
	return err
}

func (a *app) renderMessages(w http.ResponseWriter, r *http.Request, p page, screen string) {
	if err := p.prepareBodies(r.Context(), a.db, a.links); err != nil {
		web.Failure(w, r, err)
		return
	}
	p.render(w, r, screen, http.StatusOK)
}

// Campfire strips surrounding whitespace only after removing a known
// shortcode. A space between two Unicode emoji still counts as text.
func (images emojiImages) OnlyEmoji(text string) bool {
	if len(images) != 0 && strings.Contains(text, ":") {
		rest := shortcode.ReplaceAllStringFunc(text, func(code string) string {
			if _, ok := images[code]; ok {
				return ""
			}
			return code
		})
		if len(rest) != len(text) {
			text = strings.Trim(rest, " \t\n\r\v\f\x00")
			if text == "" {
				return true
			}
		}
	}
	return allEmoji.MatchString(text)
}

func (images emojiImages) Text(text string) template.HTML {
	return template.HTML(images.replace(template.HTMLEscapeString(text)))
}

// Input is already escaped. The only inserted values are an integer ID
// and a shortcode matched by the restricted ASCII pattern above.
func (images emojiImages) replace(escaped string) string {
	if len(images) == 0 {
		return escaped
	}
	return shortcode.ReplaceAllStringFunc(escaped, func(code string) string {
		id, ok := images[code]
		if !ok {
			return code
		}
		return `<img class="custom-emoji" loading="lazy" src="/account/custom_emojis/` + strconv.FormatInt(id, 10) + `" alt="` + code + `" title="` + code + `">`
	})
}

func (images emojiImages) bodyMarkup(m chat.Message) template.HTML {
	markup := formatted(m)
	if markup == "" {
		return "<p>" + images.Text(m.Body) + "</p>"
	}
	return images.rich(markup)
}

// Preserve the sanitizer's output byte for byte outside replaced text.
// Editing and the shared rich text cache retain the original shortcodes.
func (images emojiImages) rich(markup template.HTML) template.HTML {
	if len(images) == 0 {
		return markup
	}
	tokens := html.NewTokenizer(strings.NewReader(string(markup)))
	var out strings.Builder
	depth := 0
	for {
		kind := tokens.Next()
		if kind == html.ErrorToken {
			return template.HTML(out.String())
		}
		raw := string(tokens.Raw())
		switch kind {
		case html.StartTagToken, html.EndTagToken:
			name, _ := tokens.TagName()
			if string(name) == "pre" || string(name) == "code" {
				if kind == html.StartTagToken {
					depth++
				} else {
					depth--
				}
			}
		case html.TextToken:
			if depth == 0 {
				raw = images.replace(raw)
			}
		}
		out.WriteString(raw)
	}
}
