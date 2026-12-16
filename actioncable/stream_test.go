package actioncable_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
)

func TestStreamFrom(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	log := sqliteLog(t)
	listener := cable.Stream{Source: log}.Shared()
	if _, err := actioncable.StreamFrom(ctx, listener, "room", nil); err == nil {
		t.Fatal("missing delivery policy")
	}
	post := func(text string) {
		t.Helper()
		if _, err := log.Broadcast(ctx, "room", []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	post("before")
	ch, err := actioncable.StreamFrom(ctx, listener, "room", func(ctx context.Context, payload []byte) (any, error) {
		switch string(payload) {
		case "hidden":
			return nil, nil
		case "revoked":
			return nil, actioncable.ErrReject
		default:
			return "visible: " + string(payload), nil
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	// Published after subscription but before the server starts the producer.
	for _, v := range []string{"one", "hidden", "two", "revoked", "late"} {
		post(v)
	}
	var got []string
	err = ch.Stream(ctx, func(ctx context.Context, value any) error {
		got = append(got, value.(string))
		return nil
	})
	if !errors.Is(err, actioncable.ErrReject) || !slices.Equal(got, []string{"visible: one", "visible: two"}) {
		t.Fatalf("deliveries %q, error %v", got, err)
	}
}
