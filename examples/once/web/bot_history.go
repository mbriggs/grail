package web

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/examples/once/chat"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web"
)

const apiTime = "2006-01-02T15:04:05.000Z"

func (c *BotAccess) messageURL(id int64) string {
	return c.AbsoluteURL(web.Paths("/rooms").Nested(c.Room, "messages").Show(id))
}

type apiUser struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	AvatarURL string `json:"avatar_url"`
}

type apiMessage struct {
	ID        int64  `json:"id"`
	CreatedAt string `json:"created_at"`
	Body      struct {
		Text string `json:"plain_text"`
		HTML string `json:"html"`
	} `json:"body"`
	Creator apiUser `json:"creator"`
	Room    struct {
		ID int64 `json:"id"`
	} `json:"room"`
	URL string `json:"url"`
}

func (c *BotAccess) message(p chat.BotPost) apiMessage {
	m := apiMessage{ID: p.ID, CreatedAt: p.CreatedAt.Format(apiTime)}
	m.Body.Text, m.Body.HTML = p.Body.Text, string(p.Body.HTML)
	m.Creator = apiUser{p.CreatorID, p.Name, p.Role, c.AbsoluteURL(p.Avatar)}
	m.Room.ID = c.Room
	m.URL = c.messageURL(p.ID)
	return m
}

func (c *BotMessages) Index(ctx context.Context) (web.Response, error) {
	h := chat.History{Host: c.Request.Host}
	if !historyCursor(c.Query, &h) || h.Around != 0 {
		// A rejected cursor has no page query to check membership.
		if halt, err := c.authorizeRoom(ctx); halt != nil || err != nil {
			return halt, err
		}
		return web.Head(400), nil
	}
	// Pin credentials, membership, count and posts to the same snapshot.
	return sqlite.Snapshot(ctx, c.DB, func(db sqlite.DB) (web.Response, error) {
		if halt, err := c.authenticate(ctx, db); err != nil || halt != nil {
			return halt, err
		}
		h.Room, h.Viewer = c.Room, c.actor
		page, err := h.BotPage(ctx, db)
		if err != nil {
			return botFailure(err)
		}
		return c.history(page, h.After != 0), nil
	})
}

func (c *BotMessages) history(page chat.BotPage, newer bool) web.Response {
	c.Header().Set("X-Total-Count", strconv.FormatInt(page.Total, 10))
	if page.More {
		param, id := "before", page.Posts[0].ID
		if newer {
			param, id = "after", page.Posts[len(page.Posts)-1].ID
		}
		key := "bot"
		if !c.byHeader {
			key = strings.TrimSpace(c.key)
		}
		path := web.Paths("/rooms").Show(c.Room) + "/" + key + "/messages"
		c.Header().Set("Link", fmt.Sprintf(`<%s?%s=%d>; rel="next"`, c.AbsoluteURL(path), param, id))
	}
	messages := make([]apiMessage, len(page.Posts))
	for i, p := range page.Posts {
		messages[i] = c.message(p)
	}
	return web.RenderJSON(messages, 200)
}
