package chat

import (
	"testing"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/record/sqlite"
)

func TestTypingWakesLocalListener(t *testing.T) {
	t.Parallel()
	db, token := presenceDB(t)
	store := events.Store{DB: sqlite.Wrap(db), Hub: new(cable.Hub)}
	session := &accounts.RoomSession{Token: token, UserID: 1, RoomID: 1}
	wake, stop := store.Hub.Subscribe(TypingTopic(session.RoomID))
	defer stop()
	if err := NotifyTyping(t.Context(), store, session, true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-wake:
	default:
		t.Fatal("typing event committed without waking the room")
	}
}
