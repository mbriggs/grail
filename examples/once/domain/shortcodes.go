package domain

import (
	"context"
	"encoding/json"
	"html/template"
	"regexp"
	"strings"

	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/richtext"
)

var shortcode = regexp.MustCompile(`:[a-z0-9_+-]+:`)

// Literal shortcodes follow the current name. Signed emoji follow the original ID.
// Batch names from the rendered page, including HTML entities decoded on input.
func expandShortcodes(ctx context.Context, db sqlite.DB, bodies []messageBody) error {
	images, err := shortcodeImages(ctx, db, bodies)
	if err != nil {
		return err
	}
	for i := range bodies {
		body := &bodies[i].content
		body.OnlyEmoji = onlyEmoji(body.Text, images)
		if len(images) != 0 {
			body.HTML = richtext.ReplaceText(body.HTML, shortcode, func(code string) template.HTML { return images[code] })
		}
	}
	return nil
}

// Once strips surrounding whitespace only after removing a known shortcode.
func onlyEmoji(text string, images map[string]template.HTML) bool {
	if len(images) != 0 {
		rest := shortcode.ReplaceAllStringFunc(text, func(code string) string {
			if images[code] != "" {
				return ""
			}
			return code
		})
		if rest != text {
			text = strings.Trim(rest, " \t\n\r\v\f\x00")
			if text == "" {
				return true
			}
		}
	}
	return allEmoji.MatchString(text)
}

func shortcodeImages(ctx context.Context, db sqlite.DB, bodies []messageBody) (map[string]template.HTML, error) {
	seen := map[string]bool{}
	var names []string
	for _, body := range bodies {
		// A shortcode can span formatting in plain text, or start at a tag
		// boundary in HTML. Both views contribute to one catalog lookup.
		for _, text := range []string{string(body.content.HTML), body.content.Text} {
			if !strings.Contains(text, ":") {
				continue
			}
			for _, code := range shortcode.FindAllString(text, -1) {
				if len(code) <= 16 && !seen[code] {
					names = append(names, code[1:len(code)-1])
					seen[code] = true
				}
			}
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	data, err := json.Marshal(names)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT name,id FROM custom_emojis WHERE name IN (SELECT value FROM json_each(?))`, string(data))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	images := map[string]template.HTML{}
	for rows.Next() {
		var name, id string
		if err := rows.Scan(&name, &id); err != nil {
			return nil, err
		}
		code := ":" + name + ":"
		images[code] = emojiImageTag(id, code)
	}
	return images, rows.Err()
}
