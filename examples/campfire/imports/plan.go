package imports

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"path"
	"regexp"
)

type Plan struct {
	Members map[string]Person
	files   archive
	Source  string
	Rooms   []Room
}

type Room struct {
	ID, Name, Creator string
	Kind              string `json:"-"`
	Parent            string `json:"-"`
	Members           []string
	Files             []string `json:"-"`
	General           bool     `json:"is_general"`
	Thread            bool     `json:"-"`
}

// Inspect discovers rooms before any database writes. The caller keeps src
// open until the import ends. Slack manifests take precedence over Discord.
func Inspect(src io.ReaderAt, size int64) (Plan, error) {
	files, err := openArchive(src, size)
	if err != nil {
		return Plan{}, err
	}
	if files["users.json"].open != nil && files["channels.json"].open != nil {
		return files.slack()
	}
	return files.discord()
}

var day = regexp.MustCompile(`^[^/]+/[0-9]{4}-[0-9]{2}-[0-9]{2}\.json$`)

func (a archive) slack() (Plan, error) {
	days := make(map[string][]string)
	for _, name := range a.paths() {
		if day.MatchString(name) {
			days[path.Dir(name)] = append(days[path.Dir(name)], name)
		}
	}
	members, err := a.members()
	if err != nil {
		return Plan{}, err
	}
	p := Plan{Source: "slack", files: a, Members: members}
	for _, list := range []string{"channels", "groups", "mpims", "dms"} {
		name := list + ".json"
		if a[name].open == nil {
			continue
		}
		var rooms []Room
		if err := a.decode(name, &rooms); err != nil {
			return Plan{}, err
		}
		for _, r := range rooms {
			if r.ID == "" {
				return Plan{}, ErrUnreadable
			}
			r.Kind = list
			r.Files = days[cmp.Or(r.Name, r.ID)]
			for _, file := range r.Files {
				if err := a.checkSize(file); err != nil {
					return Plan{}, err
				}
			}
			p.Rooms = append(p.Rooms, r)
		}
	}
	return p, nil
}

func (a archive) discord() (Plan, error) {
	p := Plan{Source: "discord", files: a}
	var threads []Room
	for _, name := range a.paths() {
		head, err := a[name].read(headSize, true)
		if err != nil {
			return Plan{}, err
		}
		c, ok := channelHeader(head)
		if !ok {
			continue
		}
		if err := a.checkSize(name); err != nil {
			return Plan{}, err
		}
		r := Room{ID: c.ID, Name: cmp.Or(c.Name, "Discord"), Kind: c.Type, Files: []string{name}}
		switch c.Type {
		case "GuildPublicThread", "GuildNewsThread", "GuildPrivateThread":
			r.Thread = true
			if c.Type != "GuildPrivateThread" {
				r.Parent = c.CategoryID
			}
			threads = append(threads, r)
		default:
			p.Rooms = append(p.Rooms, r)
		}
	}
	p.Rooms = append(p.Rooms, threads...)
	if len(p.Rooms) == 0 {
		return Plan{}, ErrUnreadable
	}
	return p, nil
}

type channel struct{ ID, Name, Type, CategoryID string }

// Stop at the top-level messages array. The preview can end mid-message.
func channelHeader(head []byte) (channel, bool) {
	var c channel
	d := jsontext.NewDecoder(bytes.NewReader(head))
	if tok, err := d.ReadToken(); err != nil || tok.Kind() != '{' {
		return c, false
	}
	for {
		key, err := d.ReadToken()
		if err != nil || key.Kind() != '"' {
			return c, false
		}
		switch key.String() {
		case "channel":
			err = json.UnmarshalDecode(d, &c, json.MatchCaseInsensitiveNames(true))
		case "messages":
			return c, c.ID != "" && d.PeekKind() == '['
		default:
			err = d.SkipValue()
		}
		if err != nil {
			return c, false
		}
	}
}
