package web

import (
	"crypto/rand"
	"encoding/json"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/examples/campfire/chat"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web"
)

type personOption struct {
	Name   string `json:"name"`
	Value  int64  `json:"value"`
	Token  string `json:"sgid"`
	Avatar string `json:"avatar_url"`
}

// Deployments reuse the configured rotating verifier with distinct message
// prefixes. Standalone HTTP handlers get a private key for their lifetime.
func linkVerifier(streams *signed.Verifier[string]) *signed.Verifier[string] {
	if streams != nil {
		return streams
	}
	key := make([]byte, 32)
	rand.Read(key)
	verifier, _ := signed.New[string]("link", key)
	return verifier
}

func (a *app) mentionID(token string) (int64, bool) {
	payload, err := a.links.Verify(token)
	if err != nil {
		return 0, false
	}
	raw, ok := strings.CutPrefix(payload, "gid://campfire/User/")
	if !ok {
		raw, ok = strings.CutPrefix(payload, "mention:")
	} // Existing avatar links.
	id, err := strconv.ParseInt(raw, 10, 64)
	return id, ok && err == nil && id > 0 && raw == strconv.FormatInt(id, 10)
}

func (a *app) suggestPeople(w http.ResponseWriter, r *http.Request, s chat.Session) {
	params := r.URL.Query()
	filter := params.Get("filter")
	if strings.TrimSpace(filter) == "" {
		filter = params.Get("query")
	}
	if strings.TrimSpace(filter) == "" {
		filter = ""
	}
	var room int64
	if raw := params.Get("room_id"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			http.NotFound(w, r)
			return
		}
		room = id
	}
	number := 1
	if raw := params.Get("page"); raw != "" {
		number, _ = strconv.Atoi(raw)
	}
	people, err := s.User.SuggestPeople(r.Context(), a.db, room, filter, number)
	if err != nil {
		roomActionFailure(w, r, err)
		return
	}
	asJSON := strings.HasSuffix(r.URL.Path, ".json")
	if !asJSON {
		w.Header().Add("Vary", "Accept")
		asJSON = web.Negotiate(r, web.HTML, web.JSON) == web.JSON
	}
	options := make([]personOption, len(people))
	for i, person := range people {
		token, err := a.links.SignURL("gid://campfire/User/"+strconv.FormatInt(person.ID, 10), time.Time{})
		if err != nil {
			web.Failure(w, r, err)
			return
		}
		name := person.Name
		if asJSON {
			name = html.EscapeString(name)
		}
		options[i] = personOption{Name: name, Value: person.ID, Token: token, Avatar: "/users/" + token + "/avatar"}
	}
	if asJSON {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(options)
		return
	}
	page{Options: options}.render(w, r, "personOptions", http.StatusOK)
}
