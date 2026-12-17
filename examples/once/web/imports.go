package web

import (
	"context"
	"fmt"
	"math"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

const importsPath = "/account/imports"

type Imports struct {
	ApplicationController
	uploads *web.UploadLimit
	run     domain.ImportRun
}

func (c Imports) actions() web.Actions {
	c.Paths, c.Heading = "/account/edit", "Bring your past conversations"
	newPage := web.Page("imports/new", (*Imports).alert)
	show := web.Page("imports/show", (*Imports).Show)
	c.Views = loadViews(newPage, show)
	return web.BindActions(c, web.Methods[*Imports]{
		New: newPage.Run, Create: (*Imports).Create, Show: show.Run,
		Custom: web.Custom[*Imports]{"Retry": (*Imports).Retry},
	}, web.HTMLOnly)
}

func (*Imports) Filters() web.Filters[*Imports] {
	return web.Filters[*Imports]{
		{Before: (*Imports).requireAdmin},
		{Before: (*Imports).running, Except: []string{"Show"}},
		{Before: (*Imports).completed, Only: []string{"Show"}},
	}
}

func (c *Imports) running(ctx context.Context) (web.Response, error) {
	run, err := domain.RunningImport(ctx, c.DB)
	if err != nil || run == nil {
		return nil, err
	}
	return c.found(web.Paths(importsPath).Show(run.ID)), nil
}

func (c *Imports) Create(ctx context.Context) (web.Response, error) {
	r := c.Request
	var file *storage.Upload
	var err error
	if r.Header.Get("Content-Type") == "application/octet-stream" {
		release, ok := c.uploads.Try()
		if !ok {
			c.Header().Set("Retry-After", "1")
			return status(503), nil
		}
		defer release()
		file, err = storage.SpoolUpload(r.Body, "export", "", math.MaxInt64)
	} else {
		header, ok := web.SingleFile(r, "import[export]", math.MaxInt64)
		if !ok || header == nil {
			return status(400), nil
		}
		file, err = storage.OpenUpload(header)
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return c.progress(domain.StartImport(ctx, c.DB, c.UserID, file))
}

func (c *Imports) Retry(ctx context.Context) (web.Response, error) {
	id, err := web.ID(c.Request)
	if err != nil {
		return nil, err
	}
	return c.progress(domain.RetryImport(ctx, c.DB, c.UserID, id))
}

func (c *Imports) progress(id int64, err error) (web.Response, error) {
	if err != nil {
		return nil, err
	}
	return c.found(web.Paths(importsPath).Show(id)), nil
}

func (c *Imports) completed(ctx context.Context) (web.Response, error) {
	id, err := web.ID(c.Request)
	if err != nil {
		return nil, err
	}
	run, err := domain.ImportProgress(ctx, c.DB, id)
	if err != nil {
		return nil, err
	}
	if run.Status == "completed" {
		room, err := domain.Rooms.First(ctx, c.DB)
		if err != nil {
			return nil, err
		}
		return c.found(web.Paths("/rooms").Show(room.ID)), nil
	}
	c.run = run
	return nil, nil
}

func (c *Imports) Show(context.Context) (domain.ImportRun, error) {
	c.Heading = "Importing"
	if c.run.Failure == "" {
		c.Header().Set("Refresh", "60")
	}
	return c.run, nil
}

func (c *Imports) RetryPath(id int64) string { return web.Paths(importsPath).Show(id) + "/retry" }

func (c *Imports) Reason(failure string) string {
	switch failure {
	case "unreadable":
		return "This isn't a Slack or Discord export"
	case "too_large":
		return "One of the files in this export is too large to read"
	case "stalled":
		return "The import stopped making progress. Try again to pick up where it left off."
	default:
		return "Something went wrong while importing. Try again to pick up where it left off."
	}
}

func (c *Imports) RoomCount(n int64) string {
	if n == 1 {
		return "1 room"
	}
	return fmt.Sprintf("%d rooms", n)
}
