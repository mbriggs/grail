package account

import (
	"context"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/examples/campfire/web/helpers"
	"github.com/mbriggs/grail/web"
)

type CustomStylesController struct{ BaseController }

func (c CustomStylesController) actions() web.Actions {
	c.Heading = "Custom CSS"
	edit := web.Page("account/custom_styles/edit", (*CustomStylesController).Edit)
	c.LoadViews(edit)
	return web.BindActions(c, web.Methods[*CustomStylesController]{Show: (*CustomStylesController).Show, Edit: edit.Run, Update: (*CustomStylesController).Update})
}

func (*CustomStylesController) Filters() web.Filters[*CustomStylesController] {
	return web.Filters[*CustomStylesController]{
		{Skip: "session", Only: []string{"Show"}},
		{Before: (*CustomStylesController).requireAdmin, Except: []string{"Show"}},
	}
}

func (c *CustomStylesController) Show(ctx context.Context) (web.Response, error) {
	css, err := accounts.Styles(ctx, c.DB)
	if err != nil {
		return nil, err
	}
	return accountCache.Bytes(c.Request, "text/css; charset=utf-8", []byte(css)), nil
}

type stylePage struct{ CSS, Notice string }

func (c *CustomStylesController) Edit(ctx context.Context) (stylePage, error) {
	css, err := accounts.Styles(ctx, c.DB)
	if err != nil {
		return stylePage{}, err
	}
	return stylePage{css, c.Feedback().Notice}, nil
}

func (c *CustomStylesController) Update(ctx context.Context) (web.Response, error) {
	css, err := web.ParamText(c.Request, "account[custom_styles]")
	if err != nil {
		return controllers.InvalidInput(err)
	}
	if err := accounts.SetStyles(ctx, c.DB, c.UserID, css); err != nil {
		return c.moderated(c.EditStylesPath(), err)
	}
	return c.RedirectNotice(c.EditStylesPath(), "✓")
}

func (*CustomStylesController) StyleHelp() helpers.Translations {
	return helpers.Translations{
		English:    "Add custom CSS styles. Use Caution: you could break things.",
		Spanish:    "Agrega estilos CSS personalizados. Usa precaución: podrías romper cosas.",
		French:     "Ajoutez des styles CSS personnalisés. Utilisez avec précaution : vous pourriez casser des choses.",
		Hindi:      "कस्टम CSS स्टाइल जोड़ें। सावधानी बरतें: आप चीज़ों को तोड़ सकते हैं।",
		German:     "Fügen Sie benutzerdefinierte CSS-Stile hinzu. Vorsicht: Sie könnten Dinge kaputt machen.",
		Portuguese: "Adicione estilos CSS personalizados. Use com cuidado: você pode quebrar coisas.",
		Japanese:   "カスタムCSSスタイルを追加。注意: サイトが壊れる可能性があります。",
	}
}
