package web

import (
	"bytes"
	"fmt"
	"hash/crc32"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

func (c *Avatars) portrait(p accounts.Portrait) (web.Response, error) {
	data := p.Data
	photo := storage.Preview(data)
	if photo == nil {
		if p.Bot {
			var err error
			data, err = assets.ReadFile("assets/default-bot-avatar.svg")
			if err != nil {
				return nil, err
			}
		} else {
			data = initials(p)
		}
		photo = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/svg+xml")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
		}
	}
	cache := web.PublicCache{MaxAge: 30 * time.Minute, StaleWhileRevalidate: 7 * 24 * time.Hour}
	return cache.Serve(c.Request, data, photo), nil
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
