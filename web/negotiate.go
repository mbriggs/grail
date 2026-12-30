package web

import (
	"context"
	"mime"
	"net/http"
	"strings"

	"github.com/mbriggs/grail/internal/view"
)

const (
	HTML        = "text/html"
	JSON        = "application/json"
	TurboStream = view.TurboStreamType
)

// HTMLOnly adds Vary: Accept and returns 406 before dispatch when
// the client excludes HTML. Pass it to BindActions for HTML controllers.
func HTMLOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		vary(w.Header(), "Accept")
		if negotiate(r, HTML) == "" {
			w.WriteHeader(http.StatusNotAcceptable)
			return
		}
		next(w, r)
	}
}

// SensitiveHTML applies HTMLOnly to pages with private links, such as
// password resets, and never compresses them. Set the headers before negotiation and dispatch so
// rejected requests and rendering errors inherit the same policy.
func SensitiveHTML(next http.HandlerFunc) http.HandlerFunc {
	html := HTMLOnly(next)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		html(w, r.WithContext(context.WithValue(r.Context(), sensitive{}, true)))
	}
}

// Negotiate selects a response format from the offered media types and
// stages Vary: Accept during dispatch, even when no offer matches.
// Like any staged header, Vary is dropped if the action returns an error.
func (c *Controller) Negotiate(offers ...string) string {
	if h := c.Header(); h != nil {
		vary(h, "Accept")
	}
	return negotiate(c.Request, offers...)
}

func vary(h http.Header, fieldName string) {
	for _, line := range h.Values("Vary") {
		for field := range strings.SplitSeq(line, ",") {
			name := strings.Trim(field, " \t")
			if name == "*" || strings.EqualFold(name, fieldName) {
				return
			}
		}
	}
	h.Add("Vary", fieldName)
}

// negotiate selects one of the offered bare media types from Accept.
// The first offer is the default when Accept is absent. An empty result
// means no match. The caller owns fallback, status and Vary headers.
// Parameters other than q do not distinguish formats.
func negotiate(r *http.Request, offers ...string) string {
	lines := r.Header.Values("Accept")
	if len(offers) == 0 {
		return ""
	}
	if len(lines) == 0 {
		return offers[0]
	}
	// A specific exclusion overrides a broader positive wildcard. Resolve
	// the governing range for each offer before comparing their weights.
	var common [4]preference
	matches := common[:]
	if len(offers) > len(common) {
		matches = make([]preference, len(offers))
	}
	rankOffers(lines, offers, matches)
	var best preference
	var selected string
	for i, offer := range offers {
		match := matches[i]
		if match.rank > 0 && match.q > 0 && match.precedes(best) {
			best, selected = match, offer
		}
	}
	return selected
}

// WantsTurboStream reports whether Turbo sent this request, so that the answer can
// change parts of the page. It stages Vary: Accept. Accepting anything at all doesn't
// count, so other clients get the whole page or a redirect.
func (c *Controller) WantsTurboStream() bool {
	if h := c.Header(); h != nil {
		vary(h, "Accept")
	}
	var match [1]preference
	rankOffers(c.Request.Header.Values("Accept"), []string{TurboStream}, match[:])
	return match[0].rank == exactMedia && match[0].q > 0
}

// rankOffers finds the range in Accept that governs each offer.
func rankOffers(lines, offers []string, matches []preference) {
	position := 0
	for _, line := range lines {
		for line != "" {
			var part string
			part, line = cutAccept(line)
			position++
			media, q := parseRange(part)
			if q < 0 {
				continue
			}
			for i, offer := range offers {
				rank := specificity(media, offer)
				if rank > matches[i].rank || rank == matches[i].rank && q > matches[i].q {
					matches[i] = preference{rank, q, position}
				}
			}
		}
	}
}

// exactMedia is the rank of a range that names an offer without a wildcard.
const exactMedia = 3

type preference struct{ rank, q, position int }

func (p preference) precedes(other preference) bool {
	if p.q != other.q {
		return p.q > other.q
	}
	if p.rank != other.rank {
		return p.rank > other.rank
	}
	return p.position < other.position
}

func specificity(media, offer string) int {
	switch {
	case media == "*/*":
		return 1
	case strings.EqualFold(media, offer):
		return exactMedia
	case strings.HasSuffix(media, "/*"):
		group, _, _ := strings.Cut(offer, "/")
		if strings.EqualFold(group, strings.TrimSuffix(media, "/*")) {
			return 2
		}
	}
	return 0
}

func parseRange(part string) (string, int) {
	if !strings.Contains(part, ";") {
		return strings.Trim(part, " \t"), 1000
	}
	media, params, err := mime.ParseMediaType(part)
	if err != nil {
		return "", -1
	}
	if q, ok := params["q"]; ok {
		return media, quality(q)
	}
	return media, 1000
}

// RFC 9110 §12.4.2 permits up to three decimal places.
func quality(raw string) int {
	whole, fraction, _ := strings.Cut(raw, ".")
	if (whole != "0" && whole != "1") || len(fraction) > 3 {
		return -1
	}
	q := int(whole[0]-'0') * 1000
	place := 100
	for _, digit := range fraction {
		if digit < '0' || digit > '9' || whole == "1" && digit != '0' {
			return -1
		}
		q += int(digit-'0') * place
		place /= 10
	}
	return q
}

// Commas inside quoted parameter values belong to the same media range.
func cutAccept(line string) (string, string) {
	quoted := false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '"':
			quoted = !quoted
		case '\\':
			if quoted {
				i++
			}
		case ',':
			if !quoted {
				return line[:i], line[i+1:]
			}
		}
	}
	return line, ""
}
