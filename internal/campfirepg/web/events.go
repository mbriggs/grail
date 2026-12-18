package web

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/mbriggs/grail/internal/campfirepg/chat"
	"github.com/mbriggs/grail/web"
)

func (a *app) roomAccess(ctx context.Context, s chat.Session, room int64) (bool, error) {
	return s.RoomMembership(room).Exists(ctx, a.db)
}

// Each stream carries only refresh signals. The ordinary page request
// authorizes and renders content, including viewer-specific controls.
func (a *app) events(w http.ResponseWriter, r *http.Request, s chat.Session) {
	room, err := web.ID(r)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	changes, unsubscribe := a.cable.Subscribe(fmt.Sprintf("room:%d", room), fmt.Sprintf("user:%d", s.UserID), fmt.Sprintf("rooms:%d", s.UserID))
	defer unsubscribe()
	allowed, err := a.roomAccess(r.Context(), s, room)
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	if !allowed {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	if r.Method == "HEAD" {
		return
	}
	controller := http.NewResponseController(w)
	send := func(event string) error {
		if _, err := fmt.Fprintf(w, "%s\n\n", event); err != nil {
			return err
		}
		return controller.Flush()
	}
	// Catch up on the gap between rendering the page and subscribing.
	if send("data: refresh") != nil {
		return
	}
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		event := "data: refresh"
		select {
		case <-a.shutdown:
			return
		case <-r.Context().Done():
			return
		case <-changes:
		case <-tick.C:
			event = ": heartbeat"
		}
		allowed, err = a.roomAccess(r.Context(), s, room)
		if err != nil {
			return
		}
		if !allowed {
			send("data: revoked")
			return
		}
		if send(event) != nil {
			return
		}
	}
}
