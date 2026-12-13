package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"grail/actioncable"
	"grail/examples/campfire/chat"
)

const refreshStream = `<turbo-stream action="refresh"></turbo-stream>`

func streamName(model string, id int64, suffix string) string {
	gid := fmt.Sprintf("gid://campfire/%s/%d", model, id)
	return base64.RawURLEncoding.EncodeToString([]byte(gid)) + ":" + suffix
}

func (a *app) verifiedStream(params json.RawMessage) (string, error) {
	var p struct {
		Token string `json:"signed_stream_name"`
	}
	if json.Unmarshal(params, &p) != nil {
		return "", actioncable.ErrReject
	}
	name, err := a.streams.Verify(p.Token)
	if err != nil {
		return "", actioncable.ErrReject
	}
	return name, nil
}

// Ignore room_id entirely on the signed channel. Only canonical Campfire
// room GlobalIDs with the messages suffix are eligible for authorization.
func (a *app) roomNumber(kind string, params json.RawMessage) (int64, error) {
	if kind == "messages" {
		name, err := a.verifiedStream(params)
		if err != nil {
			return 0, err
		}
		encoded, _, _ := strings.Cut(name, ":")
		gid, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
		if err != nil {
			return 0, actioncable.ErrReject
		}
		room, err := strconv.ParseInt(strings.TrimPrefix(string(gid), "gid://campfire/Room/"), 10, 64)
		if err != nil || room < 1 || name != streamName("Room", room, "messages") {
			return 0, actioncable.ErrReject
		}
		return room, nil
	}
	var id struct {
		Room json.Number `json:"room_id"`
	}
	if json.Unmarshal(params, &id) != nil {
		return 0, actioncable.ErrReject
	}
	room, err := id.Room.Int64()
	if err != nil || room < 1 {
		return 0, actioncable.ErrReject
	}
	return room, nil
}

// Only sidebar streams belong on Turbo's general channel. Every notification
// is scoped to the authenticated viewer, even for the shared "rooms" name.
func (a *app) sidebar(s chat.Session, active func(context.Context) error) actioncable.Subscribe {
	return func(ctx context.Context, params json.RawMessage) (actioncable.Channel, error) {
		name, err := a.verifiedStream(params)
		if err != nil || (name != "rooms" && name != streamName("User", s.UserID, "rooms")) {
			return actioncable.Channel{}, actioncable.ErrReject
		}
		changes, stop := a.cable.Subscribe(fmt.Sprintf("user:%d", s.UserID), fmt.Sprintf("rooms:%d", s.UserID))
		return actioncable.Channel{Close: stop, Stream: func(ctx context.Context, send actioncable.Transmit) error {
			for {
				select {
				case <-ctx.Done():
					return nil
				case <-changes:
					if err := active(ctx); err != nil {
						return err
					}
					if err := send(ctx, refreshStream); err != nil {
						return err
					}
				}
			}
		}}, nil
	}
}
