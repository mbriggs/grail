package imports

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type Person struct {
	ID, Name, Email, Avatar string
	Bot, Deactivated        bool
}

type File struct{ Name, URL string }
type Reaction struct {
	Content string
	People  []Person
}

// Message retains export identities until the writer resolves them against
// the destination account. Text parts still use the source's markup.
type Message struct {
	Key, ReplyTo, Path string
	Author             Person
	CreatedAt          time.Time
	Parts              []string
	Mentions           []Person
	Files              []File
	Reactions          []Reaction
}

// Messages sorts one Slack day or Discord channel at a time. Stop immediately
// on a failed write so the job can resume from the last recorded origin.
func (p Plan) Messages(room Room, write func(Message) error) error {
	for _, name := range room.Files {
		var messages []Message
		var err error
		if p.Source == "slack" {
			messages, err = p.slackDay(room.ID, name)
		} else {
			messages, err = p.discordChannel(room, name)
		}
		if err != nil {
			return err
		}
		slices.SortStableFunc(messages, func(a, b Message) int { return a.CreatedAt.Compare(b.CreatedAt) })
		for _, m := range messages {
			m.Path = name
			if err := write(m); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *Message) react(content string, people []Person) {
	if strings.TrimSpace(content) != "" && utf8.RuneCountInString(content) <= 16 && len(people) > 0 {
		m.Reactions = append(m.Reactions, Reaction{content, people})
	}
}

func present(parts ...string) []string {
	return slices.DeleteFunc(parts, func(s string) bool { return strings.TrimSpace(s) == "" })
}

func first(parts ...string) string {
	for _, s := range parts {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}
