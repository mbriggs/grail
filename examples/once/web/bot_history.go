package web

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/web"
)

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

func (c *BotAccess) message(p domain.BotPost) apiMessage {
	m := apiMessage{ID: p.ID, CreatedAt: p.CreatedAt.Format("2006-01-02T15:04:05.000Z")}
	m.Body.Text, m.Body.HTML = p.Body.Text, string(p.Body.HTML)
	m.Creator = apiUser{p.CreatorID, p.Name, p.Role, absoluteURL(c.Request, p.Avatar)}
	m.Room.ID = c.Room
	m.URL = absoluteURL(c.Request, web.Paths("/rooms").Nested(c.Room, "messages").Show(p.ID))
	return m
}

func (c *BotMessages) Index(ctx context.Context) (web.Response, error) {
	h := domain.History{Room: c.Room, Host: c.Request.Host}
	if !historyCursor(c.Request, &h) || h.Around != 0 {
		return status(400), nil
	}
	page, err := h.BotPage(ctx, c.DB, c.key)
	if report.Single(err) && errors.Is(err, domain.ErrUnauthorized) {
		return status(403), nil
	}
	if err != nil {
		return nil, err
	}
	c.Header().Set("X-Total-Count", strconv.FormatInt(page.Total, 10))
	if page.More {
		param, id := "before", page.Posts[0].ID
		if h.After != 0 {
			param, id = "after", page.Posts[len(page.Posts)-1].ID
		}
		key := "bot"
		if !c.byHeader {
			key = strings.TrimSpace(c.key)
		}
		path := web.Paths("/rooms").Show(c.Room) + "/" + key + "/messages"
		c.Header().Set("Link", fmt.Sprintf(`<%s?%s=%d>; rel="next"`, absoluteURL(c.Request, path), param, id))
	}
	messages := make([]apiMessage, len(page.Posts))
	for i, p := range page.Posts {
		messages[i] = c.message(p)
	}
	return web.RenderJSON(messages, 200), nil
}
