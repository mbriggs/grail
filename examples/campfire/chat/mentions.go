package chat

import (
	"context"
	"database/sql"
	"errors"
	"html/template"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/paths"
	"github.com/mbriggs/grail/examples/campfire/opengraph"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/signed"
	"golang.org/x/text/cases"
)

var messageLinks = richtext.LinkPolicy{LocalPaths: true, Mailto: true}

type Suggestion struct {
	ID     int64  `json:"value"`
	Name   string `json:"name"`
	Token  string `json:"sgid"`
	Avatar string `json:"avatar_url"`
}

type attachmentKeys struct {
	avatars           accounts.AvatarPaths
	user, emoji, file *signed.Verifier[string]
	preview           *signed.Verifier[opengraph.Preview]
}

func attachmentSigners(ctx context.Context, db sqlite.DB) (attachmentKeys, error) {
	key, err := accounts.SigningSecret(ctx, db)
	if err != nil {
		return attachmentKeys{}, err
	}
	user, err := signed.New[string]("campfire/user", key)
	if err != nil {
		return attachmentKeys{}, err
	}
	emoji, err := signed.New[string]("campfire/custom-emoji", key)
	if err != nil {
		return attachmentKeys{}, err
	}
	file, err := signed.New[string]("campfire/message-file", key)
	if err != nil {
		return attachmentKeys{}, err
	}
	avatars, err := accounts.NewAvatarPaths(key)
	if err != nil {
		return attachmentKeys{}, err
	}
	preview, err := signed.New[opengraph.Preview]("campfire/preview", key)
	return attachmentKeys{avatars, user, emoji, file, preview}, err
}

type UserSearch struct {
	RoomID int64
	Query  string
	Page   int32
	Count  bool // Continue past the page for clients that request a total.
}

type SuggestionPage struct {
	Users []Suggestion
	Total int64
	More  bool
}

// Both pickers ignore blank input but preserve spaces in a search term.
func pickerTerm(query string) string {
	if strings.TrimSpace(query) == "" {
		return ""
	}
	return query
}

func (s UserSearch) directory(ctx context.Context, db *sql.DB, viewer int64) (*sql.Rows, error) {
	query := `SELECT u.id,u.name,u.avatar_version FROM chat_directory u
 JOIN chat_directory viewer ON viewer.id=?`
	args := []any{viewer}
	if s.RoomID != 0 {
		query += ` JOIN memberships m ON u.id=m.user_id
 JOIN memberships access ON access.room_id=m.room_id AND access.user_id=viewer.id
 WHERE m.room_id=?`
		args = append(args, s.RoomID)
	}
	return db.QueryContext(ctx, query+" ORDER BY lower(u.name),u.id", args...)
}

// Campfire applies SQL LIKE after Unicode folding. An unanchored match
// supplies the surrounding percent signs. Only % and _ are operators.
func directoryFilter(term string) (func(string) bool, error) {
	if !strings.ContainsAny(term, "%_") {
		return func(name string) bool { return strings.Contains(name, term) }, nil
	}
	pattern := strings.NewReplacer("%", ".*", "_", ".").Replace(regexp.QuoteMeta(term))
	re, err := regexp.Compile("(?s)" + pattern)
	if err != nil {
		return nil, err
	}
	return re.MatchString, nil
}

func (s UserSearch) Suggestions(ctx context.Context, db *sql.DB, viewer int64) (SuggestionPage, error) {
	fold := cases.Fold()
	query := fold.String(pickerTerm(s.Query))
	matches, err := directoryFilter(query)
	if err != nil {
		return SuggestionPage{}, err
	}
	keys, err := attachmentSigners(ctx, db)
	if err != nil {
		return SuggestionPage{}, err
	}
	rows, err := s.directory(ctx, db, viewer)
	if err != nil {
		return SuggestionPage{}, err
	}
	defer rows.Close()
	const size = 20
	offset := int64(max(s.Page, 1)-1) * size
	page := SuggestionPage{Users: []Suggestion{}}
	visible := false
	for (s.Count || len(page.Users) < size) && rows.Next() {
		visible = true
		var id int64
		var name string
		var version sql.NullInt64
		if err := rows.Scan(&id, &name, &version); err != nil {
			return SuggestionPage{}, err
		}
		// SQLite TEXT can contain malformed bytes from an imported directory.
		name = strings.ToValidUTF8(name, "\uFFFD")
		if query != "" && !matches(fold.String(name)) {
			continue
		}
		page.Total++
		if page.Total <= offset || len(page.Users) == size {
			continue
		}
		token, err := keys.user.Sign(strconv.FormatInt(id, 10), time.Time{})
		if err != nil {
			return SuggestionPage{}, err
		}
		avatar, err := keys.avatars.Path(id, name, version)
		if err != nil {
			return SuggestionPage{}, err
		}
		page.Users = append(page.Users, Suggestion{ID: id, Name: name, Token: token, Avatar: avatar})
	}
	if err := rows.Err(); err != nil {
		return SuggestionPage{}, err
	}
	// An authorized directory always includes the viewer before filtering.
	if !visible {
		return SuggestionPage{}, sql.ErrNoRows
	}
	page.More = page.Total > offset+size
	return page, nil
}

type EmojiSuggestion struct {
	Emoji
	Token string
}

func (e EmojiSuggestion) Image() template.HTML {
	return emojiImageTag(strconv.FormatInt(e.ID, 10), e.Shortcode())
}

func (e EmojiSuggestion) Attachment() template.HTML {
	return emojiAttachment(strconv.FormatInt(e.ID, 10), e.Shortcode())
}

func EmojiSuggestions(ctx context.Context, db *sql.DB, query string) ([]EmojiSuggestion, error) {
	keys, err := attachmentSigners(ctx, db)
	if err != nil {
		return nil, err
	}
	const matches = `SELECT id,name FROM custom_emojis WHERE instr(name,?1)>0
 ORDER BY instr(name,?1)=1 DESC,name LIMIT 20`
	return sqlite.Collect(ctx, db, matches, []any{strings.ToLower(pickerTerm(query))}, func(row sqlite.Row) (EmojiSuggestion, error) {
		var e EmojiSuggestion
		if err := row.Scan(&e.ID, &e.Name); err != nil {
			return e, err
		}
		token, err := keys.emoji.Sign(strconv.FormatInt(e.ID, 10), time.Time{})
		if err != nil {
			return e, err
		}
		// A colon here looks like a URL scheme to the editor sanitizer.
		e.Token = "emoji." + token
		return e, nil
	})
}

var ErrBody = errors.New("invalid message body")

// Scan a whole page together. Plain messages need no key or user lookup.
func (a *attachments) scan(ctx context.Context, db sqlite.DB, sources []string) ([]richtext.Document, error) {
	var signers attachmentKeys
	var keyErr error
	load := func() error {
		if signers.user == nil && keyErr == nil {
			signers, keyErr = attachmentSigners(ctx, db)
			a.avatars = signers.avatars
		}
		return keyErr
	}
	if a.stored && a.host != "" {
		for i, source := range sources {
			if !strings.Contains(source, opengraph.ContentType) {
				continue
			}
			if err := load(); err != nil {
				return nil, err
			}
			converted, err := signers.importCard(a.host, source)
			if err != nil {
				return nil, err
			}
			sources[i] = converted
		}
	}
	verify := func(token string) (string, error) {
		if err := load(); err != nil {
			return "", err
		}
		if raw, ok := strings.CutPrefix(token, "file."); ok {
			id, err := signers.file.Verify(raw)
			return "file:" + id, err
		}
		if raw, ok := strings.CutPrefix(token, "emoji."); ok {
			id, err := signers.emoji.Verify(raw)
			return "emoji:" + id, err
		}
		if raw, ok := strings.CutPrefix(token, "preview."); ok {
			card, err := signers.preview.Verify(raw)
			if err != nil {
				return "", err
			}
			if a.host != "" {
				card = card.ForHost(a.host)
			}
			id := "preview:" + strconv.Itoa(len(a.previews))
			a.previews[id] = card
			return id, nil
		}
		return signers.user.Verify(token)
	}
	docs := make([]richtext.Document, 0, len(sources))
	for doc, err := range messageLinks.ScanEach(sources, verify) {
		if keyErr != nil {
			return nil, keyErr
		}
		if err != nil {
			bad, ok := errors.AsType[*richtext.ScanError](err)
			if !ok || a.cards == nil {
				return nil, err
			}
			// Only a display card can substitute a placeholder. Writes,
			// bot history and reindexing require the actual text.
			card := &a.cards[bad.Index]
			source := "campfire.caption"
			if card.Filename == "" {
				card.Unreadable = true
				source = "campfire.message"
			}
			report.Send(ctx, err, report.Options{Source: source})
		}
		docs = append(docs, doc)
	}
	return docs, nil
}

// Only stored messages can contain imported cards. Signed previews are
// filtered for the current host on both submission and readback.
type attachments struct {
	cards  []Post
	host   string
	stored bool
	previews
	avatars   accounts.AvatarPaths
	fileSizes map[string]int64
	images    map[string]inlineImage
}

// Deduplicate signature checks across the page, but never share a visibility
// decision across rooms. Search can return the same token in several rooms.
func (a attachments) resolve(ctx context.Context, db sqlite.DB, roomAt func(int) int64, sources []string) ([]messageBody, error) {
	docs, err := a.scan(ctx, db, sources)
	if _, malformed := errors.AsType[*richtext.ScanError](err); malformed {
		return nil, ErrBody
	}
	if err != nil {
		return nil, err
	}
	bodies := make([]messageBody, len(docs))
	ids := make(map[int64][]string)
	labels := make(map[int64]map[string]string)
	for i, doc := range docs {
		room := roomAt(i)
		refs := doc.References()
		if len(refs) > 0 && labels[room] == nil {
			labels[room] = make(map[string]string)
		}
		for _, id := range refs {
			if card, ok := a.previews[id]; ok {
				labels[room][id] = card.Title
				doc = doc.WithPlainText(a.previews.plainText)
			} else if _, seen := labels[room][id]; !seen && id != "" {
				labels[room][id] = ""
				ids[room] = append(ids[room], id)
			}
		}
		bodies[i] = messageBody{cards: a.previews, images: a.images, doc: doc.WithMissing(missingAttachment), labels: labels[room]}
	}
	if len(ids) != 0 {
		if err := a.loadLabels(ctx, db, ids, labels); err != nil {
			return nil, err
		}
	}
	return bodies, nil
}

// Walk the requested pairs first, then probe the membership and file indexes.
const attachmentLabels = `WITH wanted(room,id) AS (
 SELECT CAST(r.key AS INTEGER), ref.value FROM json_each(?) r CROSS JOIN json_each(r.value) ref
 )
 SELECT w.room,w.id,u.name,0,u.id,u.avatar_version,u.bio FROM wanted w
 CROSS JOIN memberships m ON m.room_id=w.room AND m.user_id=w.id
 JOIN chat_directory u ON u.id=m.user_id
 UNION ALL SELECT w.room,w.id,':'||e.name||':',0,NULL,NULL,'' FROM wanted w
 CROSS JOIN custom_emojis e ON e.id=substr(w.id,7) WHERE w.id GLOB 'emoji:*'
 UNION ALL SELECT w.room,w.id,f.filename,f.byte_size,NULL,NULL,''
 FROM wanted w CROSS JOIN message_files f ON f.file_id=substr(w.id,6)
 JOIN messages m ON m.id=f.message_id AND m.room_id=w.room WHERE w.id GLOB 'file:*'`

func (a attachments) loadLabels(ctx context.Context, db sqlite.DB, ids map[int64][]string, labels map[int64]map[string]string) error {
	rows, err := db.QueryContext(ctx, attachmentLabels, sqlite.JSON(ids))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name, bio string
		var room, size int64
		var user, version sql.NullInt64
		if err := rows.Scan(&room, &id, &name, &size, &user, &version, &bio); err != nil {
			return err
		}
		labels[room][id] = name
		if a.images == nil {
			continue
		}
		if user.Valid {
			path, err := a.avatars.Path(user.Int64, name, version)
			if err != nil {
				return err
			}
			a.images[id] = inlineImage{src: path, title: accounts.UserTitle(name, bio)}
		} else if strings.HasPrefix(id, "file:") {
			a.fileSizes[id] = size
		}
	}
	return rows.Err()
}

func missingAttachment(id string) string {
	if strings.HasPrefix(id, "file:") {
		return "[file unavailable]"
	}
	if strings.HasPrefix(id, "emoji:") {
		return "☒"
	}
	return "@someone"
}

func emojiImageTag(id, label string) template.HTML {
	alt := template.HTMLEscapeString(label)
	return template.HTML(`<img class="custom-emoji" src="` + paths.EmojisPath + `/` + template.HTMLEscapeString(id) + `" alt="` + alt + `" title="` + alt + `" loading="lazy">`)
}

func emojiAttachment(number, label string) template.HTML {
	return emojiImageTag(number, label) + template.HTML(`<span class="for-screen-reader" aria-hidden="true">`+template.HTMLEscapeString(label)+`</span>`)
}

func (s Suggestion) Attachment() template.HTML {
	return mention(strconv.FormatInt(s.ID, 10), s.Name, inlineImage{src: s.Avatar}, false)
}

type inlineImage struct{ src, title string }

func mention(id, label string, avatar inlineImage, link bool) template.HTML {
	id, label = template.HTMLEscapeString(id), template.HTMLEscapeString(label)
	image := `<img src="` + template.HTMLEscapeString(avatar.src) + `" alt="" width="18" height="18">`
	if link {
		image = `<a href="` + paths.UsersPath + "/" + id + `" title="` + template.HTMLEscapeString(avatar.title) + `" aria-label="Profile of ` + label + `">` + image + `</a>`
	}
	return template.HTML(`<span class="mention" data-mention="` + id + `">` + image + label + `</span>`)
}

func (b messageBody) editable() (richtext.Content, error) {
	return b.doc.EditorWith(b.labels, "@someone", func(id, label string) (string, template.HTML, error) {
		if strings.HasPrefix(id, "file:") {
			return "application/vnd.campfire.file", template.HTML(template.HTMLEscapeString(label)), nil
		}
		if card, ok := b.cards[id]; ok {
			return opengraph.ContentType, card.HTML(), nil
		}
		if number, ok := strings.CutPrefix(id, "emoji:"); ok {
			return "application/vnd.campfire.custom-emoji", emojiAttachment(number, label), nil
		}
		return "application/vnd.campfire.mention", mention(id, label, b.images[id], false), nil
	})
}

// Once uses number_to_human_size with three significant digits.
func fileSize(bytes int64) string {
	if bytes == 1 {
		return "1 Byte"
	}
	if bytes < 1024 {
		return strconv.FormatInt(bytes, 10) + " Bytes"
	}
	n := float64(bytes)
	var unit string
	for _, unit = range []string{"KB", "MB", "GB", "TB", "PB", "EB"} {
		n /= 1024
		if n < 1024 {
			break
		}
	}
	scale := math.Pow10(2 - int(math.Log10(n)))
	return strconv.FormatFloat(math.Round(n*scale)/scale, 'f', -1, 64) + " " + unit
}

func (a attachments) displayAttachment(ref richtext.Inline) (template.HTML, error) {
	if ref.InCode {
		return "", nil
	}
	id, label := ref.ID, ref.Label
	if strings.HasPrefix(id, "file:") {
		return template.HTML(`<span class="attachment__name">` + template.HTMLEscapeString(label) +
			`</span> <span class="attachment__size">` + fileSize(a.fileSizes[id]) + `</span>`), nil
	}
	if card, ok := a.previews[id]; ok {
		if ref.InLink {
			return "", nil
		}
		return card.HTML(), nil
	}
	if number, ok := strings.CutPrefix(id, "emoji:"); ok {
		return emojiImageTag(number, label), nil
	}
	return mention(id, label, a.images[id], !ref.InLink), nil
}

type messageBody struct {
	cards   previews
	images  map[string]inlineImage
	doc     richtext.Document
	labels  map[string]string
	content Body
}

// Push and import quotes need no HTML rendering or shortcode lookup.
func resolveBody(ctx context.Context, db sqlite.DB, room int64, source string) (messageBody, error) {
	a := attachments{previews: previews{}}
	bodies, err := a.resolve(ctx, db, func(int) int64 { return room }, []string{source})
	if err != nil {
		return messageBody{}, err
	}
	return bodies[0], nil
}

// Quotes, notifications and webhook text include @names. Only a webhook omits
// its recipient, identified by the signed slot rather than its label.
func (b messageBody) plain(omit string) (string, error) {
	content, err := b.doc.WithPlainText(func(id, label string) string {
		if id == omit || strings.HasPrefix(id, "preview:") {
			return ""
		}
		if !strings.Contains(id, ":") {
			return "@" + label
		}
		return label
	}).Display(b.labels, "@someone")
	return content.Text, err
}

func messageBodies(ctx context.Context, db sqlite.DB, room int64, sources []string, archiveHost string) ([]messageBody, error) {
	return attachments{host: archiveHost, stored: true}.render(ctx, db, room, sources)
}

func (a attachments) render(ctx context.Context, db sqlite.DB, room int64, sources []string) ([]messageBody, error) {
	bodies, err := a.pageBodies(ctx, db, func(int) int64 { return room }, sources)
	if err != nil {
		return nil, err
	}
	contents := make([]*Body, len(bodies))
	for i := range bodies {
		contents[i] = &bodies[i].content
	}
	return bodies, expandShortcodes(ctx, db, contents)
}

func (a attachments) withMedia() attachments {
	a.previews = previews{}
	a.fileSizes = make(map[string]int64)
	a.images = make(map[string]inlineImage)
	return a
}

func (a attachments) pageBodies(ctx context.Context, db sqlite.DB, roomAt func(int) int64, sources []string) ([]messageBody, error) {
	a = a.withMedia()
	bodies, err := a.resolve(ctx, db, roomAt, sources)
	if err != nil {
		return nil, err
	}
	for i, b := range bodies {
		body, err := b.doc.DisplayWith(b.labels, "@someone", a.displayAttachment)
		if err != nil {
			return nil, err
		}
		ids := b.doc.References()
		if len(ids) == 1 {
			if card, ok := a.previews[ids[0]]; ok && card.Matches(body.Text) {
				body.HTML = card.HTML()
			}
		}
		bodies[i].content = Body{Content: body, ordinary: len(ids) == 0}
	}
	return bodies, nil
}

type preparedBody struct {
	refs              []string
	markup, indexText string
	display           Body
}

// Resolve and authorize submitted references inside the message transaction.
func (d Draft) prepareBody(ctx context.Context, tx *sqlite.Tx, room int64, filename, host string) (preparedBody, error) {
	if d.Body == "" && filename != "" {
		return preparedBody{}, nil
	}
	// Action Text strips the source before parsing, preserving spaces inside tags.
	input := strings.Trim(d.Body, " \t\n\r\v\f")
	bodies, err := attachments{host: host}.render(ctx, tx, room, []string{input})
	if err != nil {
		return preparedBody{}, err
	}
	body := bodies[0]
	refs := body.doc.References()
	for _, id := range refs {
		if body.labels[id] == "" {
			return preparedBody{}, ErrBody
		}
	}
	if strings.TrimSpace(body.content.Text) == "" {
		// Editors can submit an empty paragraph. Store it as an absent
		// caption so later file replacements also rename the search entry.
		if filename != "" && len(refs) == 0 {
			return preparedBody{}, nil
		}
		return preparedBody{}, ErrBody
	}
	markup, text, err := body.doc.Stored(body.labels, "@someone", "@")
	return preparedBody{refs, markup, text, body.content}, err
}
