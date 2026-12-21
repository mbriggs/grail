package users

import (
	"context"
	"crypto/sha256"
	"fmt"
	"hash/crc32"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"unicode"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/web/controllers"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

type AvatarsController struct {
	controllers.ApplicationController
}

func (c AvatarsController) actions() web.Actions {
	return web.BindActions(c, web.Methods[*AvatarsController]{Show: (*AvatarsController).Show, Destroy: (*AvatarsController).Destroy})
}

func (c *AvatarsController) Destroy(ctx context.Context) (web.Response, error) {
	_, err := accounts.Avatars.Where(accounts.Avatars.UserID.Eq(c.UserID)).DeleteAll(ctx, c.Records())
	return c.Redirect(paths.ProfilePath, 302), err
}

func (c *AvatarsController) Show(ctx context.Context) (web.Response, error) {
	p, err := accounts.PortraitFor(ctx, c.Records(), c.Request.PathValue("token"))
	if err != nil {
		return nil, err
	}
	if photo := storage.Preview(p.Data); photo != nil {
		c.Header().Set("Cache-Control", "private, no-cache")
		c.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(p.Data)))
		return web.Stream(func(w http.ResponseWriter) { photo(w, c.Request) }), nil
	}
	var svg []byte
	if p.Bot {
		svg, err = fs.ReadFile(c.Files, "assets/default-bot-avatar.svg")
		if err != nil {
			return nil, err
		}
	} else {
		svg = initials(p)
	}
	c.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	c.Header().Set("X-Content-Type-Options", "nosniff")
	return web.Stream(func(w http.ResponseWriter) {
		web.ServePrivate(w, c.Request, "image/svg+xml", svg)
	}), nil
}

var avatarColors = [...]string{
	"#AF2E1B", "#CC6324", "#3B4B59", "#BFA07A", "#ED8008", "#ED3F1C", "#BF1B1B", "#736B1E", "#D07B53",
	"#736356", "#AD1D1D", "#BF7C2A", "#C09C6F", "#698F9C", "#7C956B", "#5D618F", "#3B3633", "#67695E",
}

// Once uses Ruby /\b\w/. Boundaries recognize Unicode word characters
// but only ASCII word initials can enter the SVG.
func initials(p accounts.Portrait) []byte {
	var letters strings.Builder
	word := false
	for _, r := range p.Name {
		next := unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || unicode.Is(unicode.Pc, r)
		if next && !word && r < 128 {
			letters.WriteRune(r)
		}
		word = next
	}
	color := avatarColors[crc32.ChecksumIEEE([]byte(strconv.FormatInt(p.ID, 10)))%uint32(len(avatarColors))]
	fit := ""
	if letters.Len() >= 3 {
		fit = `textLength="85%" lengthAdjust="spacingAndGlyphs"`
	}
	return fmt.Appendf(nil, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512">
<rect width="100%%" height="100%%" rx="50" fill="%s"/>
<text x="50%%" y="50%%" fill="white" text-anchor="middle" dy="0.35em" %s font-family="system-ui,sans-serif" font-size="230" font-weight="800" letter-spacing="-5">%s</text>
</svg>`, color, fit, letters.String())
}
