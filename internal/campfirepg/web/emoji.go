package web

import (
	"bytes"
	"html"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/web"
)

const emojiPath = "/account/custom_emojis"

func (a *app) suggestEmoji(w http.ResponseWriter, r *http.Request, _ chat.Session) {
	entries, err := chat.SuggestEmoji(r.Context(), a.db, r.URL.Query().Get("filter"))
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	options := make([]emojiOption, 0, len(entries))
	for _, e := range entries {
		token, err := a.links.SignURL("gid://campfire/CustomEmoji/"+strconv.FormatInt(e.ID, 10), time.Time{})
		if err != nil {
			web.Failure(w, r, err)
			return
		}
		options = append(options, emojiOption{e.ID, e.Name, token})
	}
	renderAccount(w, r, http.StatusOK, emojiOptionsView, options)
}

func (a *app) emojiIndex(w http.ResponseWriter, r *http.Request, s chat.Session) {
	account, err := chat.Accounts.Find(r.Context(), a.db, 1)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	p := emojiData{Viewer: *s.User, CanCreate: account.CanAddEmoji(*s.User)}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !p.CanCreate {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		p.Name = r.PostForm.Get("custom_emoji[name]")
		err = a.addEmoji(r, p.Viewer, p.Name)
		p.Alert = inputMessage(err, chat.ErrEmojiName, chat.ErrEmojiTaken, chat.ErrEmojiImage)
		switch {
		case err == nil:
			http.Redirect(w, r, emojiPath, http.StatusFound)
			return
		case p.Alert != "":
			status = http.StatusUnprocessableEntity
		default:
			roomActionFailure(w, r, err)
			return
		}
		w.Header().Add("Vary", "Accept")
		if web.Negotiate(r, web.HTML, web.TurboStream) == web.TurboStream {
			w.Header().Set("Content-Type", web.TurboStream+"; charset=utf-8")
			w.WriteHeader(status)
			io.WriteString(w, `<turbo-stream action="replace" target="custom_emoji_errors"><template><div id="custom_emoji_errors"><p role="alert">`+html.EscapeString(p.Alert)+`</p></div></template></turbo-stream>`)
			return
		}
	}
	p.Emojis, err = chat.Emojis(r.Context(), a.db)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	renderAccount(w, r, status, emojisView, p)
}

func (a *app) addEmoji(r *http.Request, u chat.User, name string) error {
	image, err := singleUpload(r, "custom_emoji[image]", chat.MaxEmojiSize, chat.ErrEmojiImage)
	if err != nil {
		return err
	}
	if image == nil {
		return chat.ErrEmojiImage
	}
	return u.AddEmoji(r.Context(), a.db, name, image.Data)
}

func (a *app) emojiImage(w http.ResponseWriter, r *http.Request, _ chat.Session) {
	id, err := web.ID(r)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	emoji, err := chat.CustomEmojis.Find(r.Context(), a.db, id)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", emoji.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	http.ServeContent(w, r, emoji.Name, emoji.UpdatedAt, bytes.NewReader(emoji.Image))
}

func (a *app) removeEmoji(w http.ResponseWriter, r *http.Request, s chat.Session) {
	id, err := web.ID(r)
	if err == nil {
		err = s.User.RemoveEmoji(r.Context(), a.db, id)
	}
	if err != nil {
		roomActionFailure(w, r, err)
		return
	}
	http.Redirect(w, r, emojiPath, http.StatusFound)
}
