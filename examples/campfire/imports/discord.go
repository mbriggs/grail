package imports

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"strings"
	"time"
)

type discordUser struct {
	ID, Name, Nickname, AvatarURL string
	IsBot                         bool
}

func (u discordUser) person() Person {
	return Person{ID: u.ID, Name: first(u.Nickname, u.Name), Avatar: u.AvatarURL, Bot: u.IsBot}
}

type discordMessage struct {
	ID, Timestamp, Content string
	Type                   jsontext.Value
	Author                 discordUser
	Mentions               []discordUser
	Reference              struct{ MessageID string }
	Attachments            []struct{ FileName, URL string }
	Embeds                 []struct {
		Title, Description string
		Fields             []struct{ Name, Value string }
	}
	Reactions []struct {
		Emoji struct{ ID, Name string }
		Users []discordUser
	}
}

// DiscordChatExporter emits numbers for types it doesn't recognize,
// including slash command replies. Keep those alongside normal messages.
func (row *discordMessage) system() bool {
	var kind string
	if json.Unmarshal(row.Type, &kind) != nil {
		return false
	}
	switch kind {
	case "RecipientAdd", "RecipientRemove", "Call", "ChannelNameChange", "ChannelIconChange", "ChannelPinnedMessage", "GuildMemberJoin", "ThreadCreated":
		return true
	}
	return false
}

func (p Plan) discordChannel(room Room, name string) ([]Message, error) {
	var channel struct{ Messages []discordMessage }
	if err := p.files.decode(name, &channel); err != nil {
		return nil, err
	}
	var messages []Message
	for i := range channel.Messages {
		row := &channel.Messages[i]
		if row.system() {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, row.Timestamp)
		if err != nil || row.ID == "" || row.Author.ID == "" {
			return nil, ErrUnreadable
		}
		m := Message{Key: "discord/message/" + row.ID, CreatedAt: at.UTC(), Author: row.Author.person(), Parts: present(row.Content)}
		if id := row.Reference.MessageID; id != "" {
			m.ReplyTo = "discord/message/" + id
		} else if room.Thread {
			m.ReplyTo = "discord/message/" + room.ID
		}
		row.extras(&m)
		messages = append(messages, m)
	}
	return messages, nil
}

func (row *discordMessage) extras(m *Message) {
	for _, u := range row.Mentions {
		m.Mentions = append(m.Mentions, u.person())
	}
	for _, a := range row.Attachments {
		m.Files = append(m.Files, File{a.FileName, a.URL})
	}
	for _, r := range row.Reactions {
		name := r.Emoji.Name
		if r.Emoji.ID != "" {
			name = ":" + name + ":"
		}
		var people []Person
		for _, u := range r.Users {
			people = append(people, u.person())
		}
		m.react(name, people)
	}
	// Ordinary messages already contain the URL behind their link preview.
	if len(m.Parts) > 0 && !m.Author.Bot {
		return
	}
	for _, embed := range row.Embeds {
		parts := present(embed.Title, embed.Description)
		for _, f := range embed.Fields {
			parts = append(parts, "**"+f.Name+"**\n"+f.Value)
		}
		if len(parts) > 0 {
			m.Parts = append(m.Parts, strings.Join(parts, "\n"))
		}
	}
}
