package actioncable_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/mbriggs/grail/actioncable"
	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/internal/testdb"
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

func TestForwardPostgres(t *testing.T) {
	exerciseForward(t, cable.Postgres{DB: testdb.Postgres(t, cable.Migrations())})
}

func TestForward(t *testing.T) {
	exerciseForward(t, sqliteLog(t))
}

func exerciseForward(t *testing.T, log retainedLog) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	listener := cable.Stream{Source: log, BatchSize: 8}.Shared()
	if _, err := actioncable.Forward[string](ctx, listener, "room", nil); err == nil {
		t.Fatal("accepted missing authorization")
	}
	denied := func(context.Context) error { return actioncable.ErrReject }
	// A canceled context would fail on Head. Check access before opening the cursor.
	stopped, stop := context.WithCancel(ctx)
	stop()
	if _, err := actioncable.Forward[string](stopped, listener, "room", denied); err != actioncable.ErrReject {
		t.Fatal(err)
	}
	var checks int
	var revoked bool
	ch, err := actioncable.Forward[string](ctx, listener, "room", func(context.Context) error {
		checks++
		if revoked {
			return actioncable.ErrUnauthorized
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	for _, text := range []string{"one", "two", "three"} {
		if _, err := log.Broadcast(ctx, "room", []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	var got []any
	err = ch.Stream(ctx, func(_ context.Context, value any) error {
		if revoked {
			t.Fatal("delivery after revocation", value)
		}
		got = append(got, value)
		revoked = true
		return nil
	})
	if err != actioncable.ErrUnauthorized || checks != 3 || len(got) != 1 || got[0] != "one" {
		t.Fatalf("checks %d, messages %v, error %v", checks, got, err)
	}
}
