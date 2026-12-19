package helpers

import (
	"strconv"

	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/web"
)

type AccountHelper struct{}

func (AccountHelper) AccountPath() string { return paths.AccountPath }

func (AccountHelper) EditAccountPath() string { return paths.EditAccount }

func (AccountHelper) PeoplePath() string { return "/" + paths.People }

func (AccountHelper) PeopleFrame(page int64) string { return "people_" + strconv.FormatInt(page, 10) }

func (AccountHelper) BotsPath() string { return "/" + paths.Bots }

func (AccountHelper) EmojisPath() string { return paths.EmojisPath }

func (AccountHelper) EditStylesPath() string { return "/" + paths.Styles + "/edit" }

func (AccountHelper) NewImportPath() string { return web.Paths(paths.ImportsPath).New() }

func (h AccountHelper) AccountUserPath(id int64) string {
	return web.Paths(h.PeoplePath()).Show(id)
}
