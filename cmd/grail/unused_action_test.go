package main

import (
	"strings"
	"testing"
)

func TestLintUnusedAction(t *testing.T) {
	t.Parallel()
	err := lintLayout(t, "controllers", map[string]string{
		"rooms_controller.go": `package controllers
import (
	"context"
	"github.com/mbriggs/grail/web"
)
type base struct { web.Controller }
func (*base) Help(context.Context) (string, error) { return "", nil }
type RoomsController struct { base }
func (c *RoomsController) Index(context.Context) (web.Response, error) { return nil, nil }
func (c *RoomsController) Show(context.Context, int64) (web.Response, error) { return nil, nil }
func (c *RoomsController) Archive(ctx context.Context) (web.Response, error) { return c.Show(ctx, 1) }
func (c *RoomsController) Forgotten(context.Context, int64) (web.Response, error) { return nil, nil }
func (c *RoomsController) Export(context.Context) (string, error) { return "", nil }
func (c *RoomsController) helper(context.Context) (string, error) { return "", nil }
func (c *RoomsController) Title(string) (string, error) { return "", nil }
func (c *RoomsController) Load(context.Context) (string, error) { return "", nil }
func (c *RoomsController) Send(context.Context, func() error) (bool, error) { return false, nil }
type loader interface { Load(context.Context) (string, error) }
func load(l loader) (string, error) { return l.Load(context.Background()) }
var _, _ = load(&RoomsController{})
//grail:ignore unused-action The importer calls this.
func (c *RoomsController) Import(context.Context) (string, error) { return "", nil }
func actions(c RoomsController) web.Actions {
	return web.BindActions(c, web.Methods[*RoomsController]{Index: (*RoomsController).Index,
		Member: web.Custom[*RoomsController]{"POST archive": (*RoomsController).Archive}})
}`,
		"unbound.go": `package controllers
import "context"
type Unbound struct{}
func () Broken(context.Context) (string, error) { return "", nil }
func (Unbound) Index(context.Context) (string, error) { return "", nil }`,
	})
	if err == nil {
		t.Fatal("found nothing")
	}
	var found []string
	for line := range strings.Lines(err.Error()) {
		if _, rest, ok := strings.Cut(line, "[unused-action] no route uses "); ok {
			name, _, _ := strings.Cut(rest, ". ")
			found = append(found, name)
		}
	}
	if got := strings.Join(found, " "); got != "RoomsController.Forgotten RoomsController.Export" {
		t.Error(got, err)
	}
}
