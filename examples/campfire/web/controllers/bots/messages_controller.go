package bots

import (
	"context"
	"fmt"
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/web"
)

type MessagesController struct {
	uploads *web.UploadLimit
	AccessController
	limit chat.AttachmentLimit
}

func (*MessagesController) Filters() web.Filters[*MessagesController] {
	return web.Filters[*MessagesController]{{Before: (*MessagesController).authorizeWrite, Except: []string{"Index"}}}
}

func (c MessagesController) actions() web.Actions {
	return web.BindActions(c, web.Methods[*MessagesController]{
		Index:   (*MessagesController).Index,
		Create:  (*MessagesController).Create,
		Update:  (*MessagesController).Update,
		Destroy: (*MessagesController).Destroy,
	})
}

func (c *MessagesController) Create(ctx context.Context) (web.Response, error) {
	return c.withDraft(ctx, c.publish)
}

func (c *MessagesController) Update(ctx context.Context) (web.Response, error) {
	if !c.canEdit {
		return web.Head(403), nil
	}
	return c.withDraft(ctx, c.replace)
}

func (c *MessagesController) Destroy(ctx context.Context) (web.Response, error) {
	if err := c.target.Destroy(ctx, c.Store, web.Renderer(c, helpers.RemovePost)); err != nil {
		return failure(err)
	}
	return web.Head(204), nil
}

func (c *MessagesController) withDraft(ctx context.Context, save controllers.SaveDraft) (web.Response, error) {
	r := c.Request
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil && r.Header.Get("Content-Type") != "" {
		return web.Head(400), nil
	}
	if media == "multipart/form-data" {
		return c.upload(ctx, save)
	}
	text, rejection := readText(r)
	if rejection != nil {
		return rejection, nil
	}
	return save(ctx, chat.Draft{Body: text})
}

func (c *MessagesController) upload(ctx context.Context, save controllers.SaveDraft) (web.Response, error) {
	r := c.Request
	done, err := web.ReceiveUpload(c, c.uploads, web.ReceiveOptions{MaxBytes: controllers.MessageFormLimit(c.limit, 0)})
	if web.ErrorStatus(err) == http.StatusRequestEntityTooLarge {
		return controllers.AttachmentTooLarge(c.limit), nil
	}
	if err != nil {
		return nil, err
	}
	defer done()
	part, ok := web.SingleFile(r, "attachment", math.MaxInt64)
	if !ok {
		return web.Head(400), nil
	}
	if part == nil || len(r.MultipartForm.File) != 1 {
		return web.Head(422), nil
	}
	return save.WithFile(ctx, chat.Draft{}, part, c.limit)
}

func (c *MessagesController) publish(ctx context.Context, draft chat.Draft) (web.Response, error) {
	id, err := c.target.Create(ctx, c.Store, draft, web.Renderer(c, helpers.AppendPost))
	if err != nil {
		return failure(err)
	}
	c.Header().Set("Location", c.messageURL(id))
	return web.Head(201), nil
}

func (c *MessagesController) replace(ctx context.Context, draft chat.Draft) (web.Response, error) {
	post, err := c.target.Update(ctx, c.Store, draft, web.Renderer(c, helpers.ReplacePost))
	if err != nil {
		return failure(err)
	}
	return web.RenderJSON(c.message(post), 200), nil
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

func (c *MessagesController) message(p chat.BotPost) apiMessage {
	m := apiMessage{ID: p.ID, CreatedAt: p.CreatedAt.Format(apiTime)}
	m.Body.Text, m.Body.HTML = p.Body.Text, string(p.Body.HTML)
	m.Creator = apiUser{p.CreatorID, p.Name, p.Role, c.AbsoluteURL(p.Avatar)}
	m.Room.ID = c.target.Room
	m.URL = c.messageURL(p.ID)
	return m
}

func (c *MessagesController) Index(ctx context.Context) (web.Response, error) {
	// Pin credentials, membership, count and posts to the same snapshot.
	return sqlite.Snapshot(ctx, c.DB, func(records record.DB) (web.Response, error) {
		if halt, err := c.authorize(ctx, records); err != nil || halt != nil {
			return halt, err
		}
		h := chat.History{Host: c.Request.Host, Room: c.target.Room, Viewer: c.actor}
		if !controllers.HistoryCursor(c.Query, &h) || len(h.Around) != 0 {
			return web.Head(400), nil
		}
		page, err := h.BotPage(ctx, records)
		if err != nil {
			return failure(err)
		}
		return c.history(page, h.After != 0), nil
	})
}

func (c *MessagesController) history(page chat.BotPage, newer bool) web.Response {
	c.Header().Set("X-Total-Count", strconv.FormatInt(c.total, 10))
	if page.More {
		param, id := "before", page.Posts[0].ID
		if newer {
			param, id = "after", page.Posts[len(page.Posts)-1].ID
		}
		key := "bot"
		if !c.byHeader {
			key = strings.TrimSpace(c.target.Key)
		}
		path := paths.BotMessages(c.target.Room, key)
		c.Header().Set("Link", fmt.Sprintf(`<%s?%s=%d>; rel="next"`, c.AbsoluteURL(path), param, id))
	}
	messages := make([]apiMessage, len(page.Posts))
	for i, p := range page.Posts {
		messages[i] = c.message(p)
	}
	return web.RenderJSON(messages, 200)
}
