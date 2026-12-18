package chat

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/record/sqlite"
)

// BotPost excludes client IDs, raw attachment tokens and private user fields.
type BotPost struct {
	ID, CreatorID      int64
	Name, Role, Avatar string
	CreatedAt          time.Time
	Body               Body
}

type BotPage struct {
	Posts []BotPost
	More  bool
}

const botHistoryFields = `SELECT m.id,m.created_at,m.body,coalesce(f.filename,''),u.id,u.name,u.role,` + accounts.AvatarFields + `
 FROM messages m JOIN users u ON u.id=m.creator_id` + accounts.AvatarJoins + `
 LEFT JOIN message_files f ON f.message_id=m.id` + historyMembership

// BotPage reads posts in the same snapshot as RoomFor.
func (h History) BotPage(ctx context.Context, db sqlite.DB) (BotPage, error) {
	rows, err := h.window(ctx, db, botHistoryFields, pageSize+1)
	if err != nil {
		return BotPage{}, err
	}
	page, err := readBotPosts(ctx, db, h.Room, h.Host, rows)
	if err != nil {
		return BotPage{}, err
	}
	if len(page.Posts) == 0 && (h.Before != 0 || h.After != 0) {
		return BotPage{}, h.checkCursor(ctx, db)
	}
	if h.After == 0 {
		slices.Reverse(page.Posts)
	}
	return page, nil
}

func readBotPosts(ctx context.Context, db sqlite.DB, room int64, host string, rows *sql.Rows) (BotPage, error) {
	var page BotPage
	defer rows.Close()
	var sources []string
	for rows.Next() {
		if len(page.Posts) == pageSize {
			page.More = true
			break
		}
		var p BotPost
		var stamp int64
		var source string
		var avatar accounts.AvatarLink
		if err := rows.Scan(&p.ID, &stamp, &source, &p.Body.Text, &p.CreatorID, &p.Name, &p.Role, &avatar.Secret, &avatar.Version); err != nil {
			return BotPage{}, err
		}
		p.CreatedAt = time.UnixMicro(stamp).UTC()
		path, err := avatar.Path(p.CreatorID, p.Name)
		if err != nil {
			return BotPage{}, err
		}
		p.Avatar = path
		page.Posts = append(page.Posts, p)
		sources = append(sources, source)
	}
	if err := rows.Close(); err != nil {
		return BotPage{}, err
	}
	if err := rows.Err(); err != nil {
		return BotPage{}, err
	}
	bodies, err := messageBodies(ctx, db, room, sources, host)
	if err != nil {
		return BotPage{}, err
	}
	for i, b := range bodies {
		page.Posts[i].Body = botBody(b.content, page.Posts[i].Body.Text)
	}
	return page, nil
}

func botBody(body Body, filename string) Body {
	if strings.TrimSpace(body.Text) == "" {
		body.Text = filename
	}
	return body
}
