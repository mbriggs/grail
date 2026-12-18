package chat

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"github.com/mbriggs/grail/examples/once/accounts"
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
	Total int64
	More  bool
}

const botHistoryFields = `SELECT m.id,m.created_at,m.body,coalesce(f.filename,''),u.id,u.name,u.role,` + accounts.AvatarFields + `
 FROM messages m JOIN users u ON u.id=m.creator_id` + accounts.AvatarJoins + `
 LEFT JOIN message_files f ON f.message_id=m.id` + historyMembership

// The credential, membership, total and posts must agree even when the
// room changes while a client is fetching a page.
func (h History) BotPage(ctx context.Context, db *sql.DB, key string) (BotPage, error) {
	return sqlite.Snapshot(ctx, db, func(reader sqlite.DB) (BotPage, error) {
		id, err := accounts.AuthenticateBot(ctx, reader, key)
		if err != nil {
			return BotPage{}, err
		}
		h.Viewer = id
		return h.botPage(ctx, reader)
	})
}

func (h History) botPage(ctx context.Context, db sqlite.DB) (BotPage, error) {
	var total int64
	err := sqlite.ScanRow(ctx, db, `SELECT r.messages_count FROM rooms r JOIN memberships m ON m.room_id=r.id WHERE r.id=? AND m.user_id=?`, []any{h.Room, h.Viewer}, &total)
	if err != nil {
		return BotPage{}, err
	}
	rows, err := h.window(ctx, db, botHistoryFields, pageSize+1)
	if err != nil {
		return BotPage{}, err
	}
	page, err := readBotPosts(ctx, db, h.Room, h.Host, rows)
	if err != nil {
		return BotPage{}, err
	}
	page.Total = total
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
		if strings.TrimSpace(b.content.Text) == "" {
			b.content.Text = page.Posts[i].Body.Text
		}
		page.Posts[i].Body = b.content
	}
	return page, nil
}
