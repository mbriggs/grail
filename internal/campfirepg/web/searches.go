package web

import (
	"net/http"
	"net/url"

	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/web"
)

func (a *app) searches(w http.ResponseWriter, r *http.Request, s chat.Session) {
	ctx := r.Context()
	term, err := chat.SearchTerm(r.URL.Query().Get("q"))
	if err != nil {
		http.Error(w, chat.ErrSearch.Error(), http.StatusUnprocessableEntity)
		return
	}
	var p page
	p.Cursor.Search = term
	p.Viewer = *s.User
	p.Messages, err = s.User.SearchMessages(ctx, a.db, term)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	recent, err := s.User.RecentSearches().All(ctx, a.db)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	if err := p.prepareBodies(ctx, a.db, a.links); err != nil {
		web.Failure(w, r, err)
		return
	}
	if err := web.Send(ctx, w, func(out http.ResponseWriter) error {
		out.Header().Set("Content-Type", "text/html; charset=utf-8")
		return p.search(out, web.Token(r), recent)
	}); err != nil {
		web.Failure(w, r, err)
	}
}

func (a *app) saveSearch(w http.ResponseWriter, r *http.Request, s chat.Session) {
	term, err := s.User.RecordSearch(r.Context(), a.db, r.PostForm.Get("q"))
	if inputMessage(err, chat.ErrSearch) != "" {
		http.Error(w, chat.ErrSearch.Error(), http.StatusUnprocessableEntity)
		return
	}
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	http.Redirect(w, r, "/searches?q="+url.QueryEscape(term), http.StatusSeeOther)
}

func (a *app) clearSearches(w http.ResponseWriter, r *http.Request, s chat.Session) {
	if err := s.User.ClearSearches(r.Context(), a.db); err != nil {
		web.Failure(w, r, err)
		return
	}
	http.Redirect(w, r, "/searches", http.StatusSeeOther)
}
