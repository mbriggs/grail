package web

import (
	"net/http"

	"github.com/mbriggs/grail/params"
)

func (a *app) showInvolvement(w http.ResponseWriter, r *http.Request, q roomRequest) error {
	settings, err := q.user.RoomInvolvement(r.Context(), a.db, q.roomID)
	if err != nil {
		return err
	}
	renderAccount(w, r, http.StatusOK, involvementView, involvementData{settings})
	return nil
}

func (a *app) updateInvolvement(w http.ResponseWriter, r *http.Request, q roomRequest) error {
	value, err := params.Scalar[string](r.PostForm["involvement"])
	if err != nil {
		http.Error(w, "Invalid notification setting.", http.StatusBadRequest)
		return nil
	}
	if err := q.user.SetInvolvement(r.Context(), a.db, q.roomID, value); err != nil {
		return err
	}
	http.Redirect(w, r, r.URL.Path, http.StatusFound)
	return nil
}
