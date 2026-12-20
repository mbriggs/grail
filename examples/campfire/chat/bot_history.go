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
	CreatedAt          time.Time
	Name, Role, Avatar string
	Body               Body
	ID, CreatorID      int64
}

type BotPage struct {
	Posts []BotPost
	More  bool
}

type botPostRow struct {
	Version                    *int64
	Body, Filename, Name, Role string
	Secret                     []byte
	ID, CreatedAt, CreatorID   int64
}

func (h History) botWindow(ctx context.Context, db sqlite.DB) ([]botPostRow, error) {
	const size = HistoryPageSize + 1
	switch {
	case h.After != 0:
		return afterBotPosts(ctx, db, h.Viewer, h.Room, h.After, size)
	case h.Before != 0:
		return beforeBotPosts(ctx, db, h.Viewer, h.Room, h.Before, size)
	default:
		return latestBotPosts(ctx, db, h.Viewer, h.Room, size)
	}
}

// BotPage reads posts in the same snapshot as RoomFor.
func (h History) BotPage(ctx context.Context, db sqlite.DB) (BotPage, error) {
	rows, err := h.botWindow(ctx, db)
	if err != nil {
		return BotPage{}, err
	}
	page := BotPage{More: len(rows) > HistoryPageSize}
	var sources []string
	for _, row := range rows[:min(len(rows), HistoryPageSize)] {
		path, pathErr := accounts.NewAvatarLink(row.Secret, row.Version).Path(row.CreatorID, row.Name)
		if pathErr != nil {
			return BotPage{}, pathErr
		}
		page.Posts = append(page.Posts, BotPost{ID: row.ID, CreatorID: row.CreatorID, Name: row.Name, Role: row.Role, Avatar: path, CreatedAt: time.UnixMicro(row.CreatedAt).UTC(), Body: Body{Text: row.Filename}})
		sources = append(sources, row.Body)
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
