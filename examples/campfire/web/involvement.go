package web

import (
	"net/http"

	"github.com/jackc/pgx/v5"
)

func (a *app) showInvolvement(w http.ResponseWriter, r *http.Request, q roomRequest) error {
	m, err := q.user.RoomInvolvement(r.Context(), a.db, q.roomID)
	if err != nil {
		return err
	}
	if m.Room == nil {
		return pgx.ErrNoRows
	}
	page{Room: *m.Room, Involvement: m.Involvement}.render(w, r, "involvement", http.StatusOK)
	return nil
}

func (a *app) updateInvolvement(w http.ResponseWriter, r *http.Request, q roomRequest) error {
	if err := q.user.SetInvolvement(r.Context(), a.db, q.roomID, r.PostForm.Get("involvement")); err != nil {
		return err
	}
	http.Redirect(w, r, r.URL.Path, http.StatusFound)
	return nil
}
