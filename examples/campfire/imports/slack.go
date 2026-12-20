package imports

import (
	"cmp"
	_ "embed"
	"encoding/json/v2"
	"strconv"
	"strings"
	"time"
)

// Once vendor/emoji-datasource/names.json, see EMOJI-LICENSE.
//
//go:embed emoji.json
var emojiJSON []byte

var emojiNames = func() map[string]string {
	var names map[string]string
	if err := json.Unmarshal(emojiJSON, &names); err != nil {
		panic(err)
	}
	return names
}()

func slackEmoji(name string) string {
	key, tone, _ := strings.Cut(strings.ReplaceAll(name, ":", ""), "skin-tone-")
	if emoji := emojiNames[key]; emoji != "" {
		if len(tone) == 1 && tone[0] >= '2' && tone[0] <= '6' {
			emoji += string('🏻' + rune(tone[0]-'2'))
		}
		return emoji
	}
	return ":" + name + ":"
}

type profile struct {
	Name, Email string
	Real        string `json:"real_name"`
	Display     string `json:"display_name"`
	Avatar      string `json:"image_192"`
	GuestAvatar string `json:"image_72"`
}

func (a archive) members() (map[string]Person, error) {
	var users []struct {
		Profile  profile
		ID, Name string
		Real     string `json:"real_name"`
		Deleted  bool
		Bot      bool `json:"is_bot"`
	}
	if err := a.decode("users.json", &users); err != nil {
		return nil, err
	}
	members := make(map[string]Person, len(users))
	for _, user := range users {
		if user.ID == "" {
			return nil, ErrUnreadable
		}
		p := user.Profile
		members[user.ID] = Person{
			ID: user.ID, Name: first(p.Real, p.Display, user.Real, user.Name, p.Name),
			Avatar: p.Avatar, Email: p.Email, Bot: user.Bot, Deactivated: user.Deleted,
		}
	}
	return members, nil
}

func (p Plan) person(id string, guest profile) Person {
	if u, ok := p.Members[id]; ok {
		return u
	}
	return Person{ID: id, Name: first(guest.Real, guest.Display, guest.Name, "Slack member "+id), Avatar: guest.GuestAvatar, Deactivated: true}
}

type slackMessage struct {
	Type, Subtype, User, Username, Text, TS string
	Thread                                  string                `json:"thread_ts"`
	Guest                                   profile               `json:"user_profile"`
	Bot                                     struct{ Name string } `json:"bot_profile"`
	Attachments                             []struct {
		Pretext, Title, Text, Fallback string
		Preview                        string `json:"from_url"`
	}
	Files []struct {
		Name, Title, Mode string
		Download          string `json:"url_private_download"`
		Private           string `json:"url_private"`
	}
	Reactions []struct {
		Name  string
		Users []string
	}
}

func (p Plan) slackDay(id, name string) ([]Message, error) {
	var rows []slackMessage
	if err := p.files.decode(name, &rows); err != nil {
		return nil, err
	}
	var messages []Message
	prefix := "slack/message/" + id + "/"
	for _, row := range rows {
		if row.Type != "message" {
			continue
		}
		switch row.Subtype {
		case "", "bot_message", "file_share", "me_message", "thread_broadcast":
		default:
			continue
		}
		at, err := slackTime(row.TS)
		if err != nil {
			return nil, err
		}
		m := Message{Key: prefix + row.TS, CreatedAt: at, Parts: present(row.Text)}
		if row.Thread != "" && row.Thread != row.TS {
			m.ReplyTo = prefix + row.Thread
		}
		if row.User != "" {
			m.Author = p.person(row.User, row.Guest)
		} else if bot := first(row.Username, row.Bot.Name); bot != "" {
			m.Author = Person{Name: bot, Bot: true}
		}
		row.extras(&m, p)
		messages = append(messages, m)
	}
	return messages, nil
}

func (row *slackMessage) extras(m *Message, p Plan) {
	for _, a := range row.Attachments {
		if a.Preview == "" {
			if parts := present(a.Pretext, a.Title, first(a.Text, a.Fallback)); len(parts) > 0 {
				m.Parts = append(m.Parts, strings.Join(parts, "\n"))
			}
		}
	}
	for _, f := range row.Files {
		switch f.Mode {
		case "tombstone", "external", "hidden_by_limit":
			continue
		}
		m.Files = append(m.Files, File{cmp.Or(f.Name, f.Title, "A file"), cmp.Or(f.Download, f.Private)})
	}
	for _, r := range row.Reactions {
		var people []Person
		for _, id := range r.Users {
			people = append(people, p.person(id, profile{}))
		}
		m.react(slackEmoji(r.Name), people)
	}
}

// Never round a Slack timestamp through float64. The original decimal
// spelling also identifies the message for replies and retries.
func slackTime(ts string) (time.Time, error) {
	sec, frac, dot := strings.Cut(ts, ".")
	seconds, err := strconv.ParseUint(sec, 10, 63)
	if err != nil || seconds > 253402300799 || len(frac) > 9 || dot && frac == "" {
		return time.Time{}, ErrUnreadable
	}
	ns, err := strconv.ParseUint((frac + "000000000")[:9], 10, 32)
	if err != nil {
		return time.Time{}, ErrUnreadable
	}
	return time.Unix(int64(seconds), int64(ns)).UTC(), nil
}
