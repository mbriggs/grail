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
	var names []string
	for _, body := range bodies {
		if !strings.Contains(string(body.content.HTML), ":") {
			continue
		}
		for _, code := range shortcode.FindAllString(string(body.content.HTML), -1) {
			if len(code) <= 16 {
				names = append(names, code[1:len(code)-1])
			}
		}
	}
	if len(names) == 0 {
		return nil
	}
	data, err := json.Marshal(names)
	if err != nil {
		return err
	}
	rows, err := db.QueryContext(ctx, `SELECT name,id FROM custom_emojis WHERE name IN (SELECT value FROM json_each(?))`, string(data))
	if err != nil {
		return err
	}
	defer rows.Close()
	images := map[string]template.HTML{}
	for rows.Next() {
		var name, id string
		if err := rows.Scan(&name, &id); err != nil {
			return err
		}
		code := ":" + name + ":"
		images[code] = emojiImageTag(id, code)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(images) > 0 {
		for i, body := range bodies {
			bodies[i].content.HTML = richtext.ReplaceText(body.content.HTML, shortcode, func(code string) template.HTML { return images[code] })
		}
	}
	return nil
}
