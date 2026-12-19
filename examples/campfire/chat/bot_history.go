package chat

import (
	"context"
	"slices"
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
	query, args := h.window(botHistoryFields, HistoryPageSize+1)
	var page BotPage
	var sources []string

	var p BotPost
	var stamp int64
	var source string
	var avatar accounts.AvatarLink
	dest := []any{&p.ID, &stamp, &source, &p.Body.Text, &p.CreatorID, &p.Name, &p.Role, &avatar.Secret, &avatar.Version}
	err := sqlite.ForEach(ctx, db, query, args, dest, func() error {
		if len(page.Posts) == HistoryPageSize {
			page.More = true
			return nil
		}
		p.CreatedAt = time.UnixMicro(stamp).UTC()
		path, err := avatar.Path(p.CreatorID, p.Name)
		if err != nil {
			return err
		}
		p.Avatar = path
		page.Posts = append(page.Posts, p)
		sources = append(sources, source)
		return nil
	})
	if err != nil {
		return BotPage{}, err
	}
	if len(page.Posts) == 0 && (h.Before != 0 || h.After != 0) {
		return BotPage{}, h.checkCursor(ctx, db)
	}
	bodies, err := messageBodies(ctx, db, h.Room, sources, h.Host)
	if err != nil {
		return BotPage{}, err
	}
	for i, b := range bodies {
		page.Posts[i].Body = botBody(b.content, page.Posts[i].Body.Text)
	}
	if h.After == 0 {
		slices.Reverse(page.Posts)
	}
	return page, nil
}

func botBody(body Body, filename string) Body {
	body.Text = plainTextBody(body.Text, filename)
	return body
}
