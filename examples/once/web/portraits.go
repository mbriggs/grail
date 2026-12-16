package web

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"hash/crc32"
	"image/png"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/mbriggs/grail/examples/once/domain"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

func (c *Avatars) portrait(p domain.Portrait) (web.Response, error) {
	data := p.Data
	_, err := png.DecodeConfig(bytes.NewReader(data))
	photo := err == nil
	if !photo {
		if p.Bot {
			data, err = assets.ReadFile("assets/default-bot-avatar.svg")
			if err != nil {
				return nil, err
			}
		} else {
			data = initials(p)
		}
	}
	return func(w http.ResponseWriter) error {
		w.Header().Set("Cache-Control", "public, max-age=1800, stale-while-revalidate=604800")
		w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(data)))
		if photo {
			storage.ServePNG(w, c.Request, bytes.NewReader(data))
		} else {
			w.Header().Set("Content-Type", "image/svg+xml")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
			http.ServeContent(w, c.Request, "", time.Time{}, bytes.NewReader(data))
		}
		return nil
	}, nil
}

var avatarColors = [...]string{
	"#AF2E1B", "#CC6324", "#3B4B59", "#BFA07A", "#ED8008", "#ED3F1C", "#BF1B1B", "#736B1E", "#D07B53",
	"#736356", "#AD1D1D", "#BF7C2A", "#C09C6F", "#698F9C", "#7C956B", "#5D618F", "#3B3633", "#67695E",
}

// Once uses Ruby /\b\w/. Boundaries recognize Unicode word characters
// but only ASCII word initials can enter the SVG.
func initials(p domain.Portrait) []byte {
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
