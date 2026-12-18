package chat

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json/v2"
	"html/template"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/cache"
	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/storage"
)

// MaxMessageBody bounds incoming message markup in bytes for browsers, bots and webhook replies.
const MaxMessageBody = 64 << 10

type Body struct {
	richtext.Content
	OnlyEmoji bool
	ordinary  bool
}

func plainTextBody(text, filename string) string {
	if strings.TrimSpace(text) == "" {
		return filename
	}
	return text
}

// Key the final pass by the exact sanitized, emoji-expanded markup. An
// edit or emoji replacement changes the key even without a timestamp bump.
// Signed slots always go through the live room and attachment checks.
var presentations = cache.NewMemory[template.HTML](32 << 20)

func (b Body) Linked() template.HTML {
	if !b.ordinary || len(b.HTML) > 1<<20 {
		return messageLinks.AutoLink(b.HTML)
	}
	if linked, ok := presentations.Get(string(b.HTML)); ok {
		return linked
	}
	linked := messageLinks.AutoLink(b.HTML)
	presentations.Set(string(b.HTML), linked, 0)
	return linked
}

type Post struct {
	Unreadable                  bool
	RoomName, Avatar            string
	CreatedAt                   int64
	ID, RoomID, CreatorID       int64
	Author, AuthorBio, ClientID string
	Body                        Body
	Filename, MediaType, FileID string
	HasPreview, HasPlayback     bool
	PreviewWidth, PreviewHeight int64
	Duration                    float64
	Boosts                      []*Reaction
}

// PresentationKey covers the complete card, including the creator and
// ordered boosts. SQL writers need not update the message timestamp.
func (p Post) PresentationKey() string {
	if !p.Body.ordinary || p.Filename != "" || len(p.Body.HTML) > 1<<20 {
		return ""
	}
	data, err := json.Marshal(p)
	if err != nil || len(data) > 1<<20 {
		return ""
	}
	return string(data)
}

func Topic(room int64) string { return "room:" + strconv.FormatInt(room, 10) + ":messages" }

func (p Post) Timestamp() string {
	return time.UnixMicro(p.CreatedAt).UTC().Format(time.RFC3339Nano)
}

const memberFrom = " FROM memberships m JOIN users u ON u.id=m.user_id "
const activeMember = " WHERE m.room_id=? AND m.user_id=? AND u.status='active'"

type Draft struct {
	Host            string // Request host for preview links on new posts.
	Body            string
	Detach          bool
	ClearCaption    bool // A file-only edit otherwise keeps its caption.
	ClientMessageID string
	File            *storage.Upload
	Limit           int64
}

type AppendPost func(Post) ([]byte, error)
type ReplacePost func(Post) ([]byte, error)

// RemovePost targets the message ID even if its content can no longer render.
type RemovePost func(int64) ([]byte, error)

// Publish renders once inside the transaction so a failed render or
// broadcast cannot leave a committed message missing from the stream.
func (d Draft) Publish(ctx context.Context, db sqlite.DB, room, user int64, render AppendPost) ([]byte, error) {
	return d.publish(ctx, db, room, user, "", render)
}

// PublishAsBot rechecks the presented key after file preparation under
// the same writer lock as membership, insertion and broadcast.
func (d Draft) PublishAsBot(ctx context.Context, db sqlite.DB, room int64, key string, render AppendPost) (int64, error) {
	var id int64
	_, err := d.publish(ctx, db, room, 0, key, func(post Post) ([]byte, error) {
		id = post.ID
		return render(post)
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (d Draft) publish(ctx context.Context, db sqlite.DB, room, user int64, key string, render AppendPost) ([]byte, error) {
	file, err := d.attachment()
	if err != nil {
		return nil, err
	}
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) ([]byte, error) {
		if user == 0 {
			bot, err := accounts.AuthenticateBot(ctx, tx, key)
			if err != nil {
				return nil, err
			}
			user = bot
		}
		return d.insert(ctx, tx, room, user, file, true, render)
	})
}

func (d Draft) insert(ctx context.Context, tx *sqlite.Tx, room, user int64, file MessageFile, notifyBots bool, render AppendPost) ([]byte, error) {
	clientID := d.ClientMessageID
	if clientID == "" {
		clientID = rand.Text()
	}
	var author, bio string
	var direct bool
	var photo accounts.AvatarLink
	err := sqlite.ScanRow(ctx, tx, "SELECT u.name,u.bio,r.type='Rooms::Direct',"+accounts.AvatarFields+memberFrom+
		"JOIN rooms r ON r.id=m.room_id"+accounts.AvatarJoins+activeMember, []any{room, user}, &author, &bio, &direct, &photo.Secret, &photo.Version)
	if err != nil {
		return nil, err
	}
	body, err := d.prepareBody(ctx, tx, room, file.Filename, d.Host)
	// Consume empty webhook acknowledgements before any writes.
	if !notifyBots && err == ErrBody {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	m, err := d.persist(ctx, tx, room, user, clientID, time.Now().UnixMicro(), body, &file)
	if err != nil {
		return nil, err
	}
	if err := m.markUnread(ctx, tx); err != nil {
		return nil, err
	}
	if err := m.enqueuePush(ctx, tx); err != nil {
		return nil, err
	}
	if notifyBots && (direct || len(body.refs) > 0) {
		if err := m.enqueueWebhooks(ctx, tx, direct, body.refs); err != nil {
			return nil, err
		}
	}
	avatar, err := photo.Path(user, author)
	if err != nil {
		return nil, err
	}
	post := Post{
		ID: m.ID, RoomID: room, CreatorID: user, Author: author, Avatar: avatar, CreatedAt: m.CreatedAt,
		AuthorBio: bio, ClientID: clientID, Body: body.display,
	}
	post.setFile(&file)
	payload, err := render(post)
	if err != nil {
		return nil, err
	}
	return payload, broadcastChange(ctx, tx, room, payload)
}

// Live posts and backdated imports share storage and indexing. Only live
// posts mark rooms unread and schedule notifications.
func (d Draft) persist(ctx context.Context, tx *sqlite.Tx, room, user int64, clientID string, created int64, body preparedBody, file *MessageFile) (Message, error) {
	m, err := Messages.Create(ctx, tx, Messages.RoomID.Set(room), Messages.CreatorID.Set(user),
		Messages.ClientMessageID.Set(clientID), Messages.Body.Set(body.markup), Messages.CreatedAt.Set(created))
	if err != nil {
		return Message{}, err
	}
	if file.Filename != "" {
		if err := d.store(ctx, tx, m.ID, file); err != nil {
			return Message{}, err
		}
	}
	if err := indexMessage(ctx, tx, m.ID, body.indexText, file.Filename); err != nil {
		return Message{}, err
	}
	return m, nil
}

// History checks membership in the same statement that reads message bodies.
// A missing anchor is distinct from an empty page. Include the ID in the
// cursor so posts with the same creation timestamp remain reachable.
type History struct {
	Host          string
	Room, Viewer  int64
	Before, After int64
	Around        []int64 // First surviving post in reading order, or a single permalink.
}

const postFields = `SELECT m.id,m.room_id,m.body,m.client_message_id,u.name,u.bio,m.creator_id,
 coalesce(f.filename,''),coalesce(f.media_type,''),f.preview IS NOT NULL,
 coalesce(f.preview_width,0),coalesce(f.preview_height,0),f.playable_size IS NOT NULL,
 coalesce(f.duration,0),coalesce(f.file_id,''),m.created_at,` + accounts.AvatarFields
const historyFields = postFields + ",'' FROM messages m"
const historyAccess = ` LEFT JOIN message_files f ON f.message_id=m.id JOIN users u ON u.id=m.creator_id` + accounts.AvatarJoins + historyMembership

// A ban revokes sessions but retains room membership. Check both the
// viewer and the membership in the snapshot that supplies the page.
const historyMembership = `
 JOIN memberships a ON a.room_id=m.room_id AND a.user_id=?1
 JOIN users viewer ON viewer.id=a.user_id AND viewer.status='active'
 WHERE m.room_id=?2`

// Include the anchor on the forward side. Each side reads a bounded
// range of messages_room in the same snapshot. NOT INDEXED forces
// outer primary-key lookups rather than walking the room in sort order.
const around = `WITH anchor AS (
 SELECT m.created_at,m.id FROM json_each(?3) shown CROSS JOIN messages m
 WHERE m.id=shown.value AND m.room_id=?2 ORDER BY shown.key LIMIT 1
) ` + historyFields + " NOT INDEXED" + historyAccess + ` AND m.id IN (
 SELECT id FROM (SELECT id FROM messages WHERE room_id=?2
 AND (created_at,id)<(SELECT created_at,id FROM anchor)
 ORDER BY created_at DESC,id DESC LIMIT ?4)
 UNION ALL
 SELECT id FROM (SELECT id FROM messages WHERE room_id=?2
 AND (created_at,id)>=(SELECT created_at,id FROM anchor)
 ORDER BY created_at,id LIMIT (?4+1))
) ORDER BY m.created_at,m.id`

func (h History) Page(ctx context.Context, db *sql.DB) ([]Post, error) {
	return sqlite.Snapshot(ctx, db, func(db sqlite.DB) ([]Post, error) {
		return h.readPage(ctx, db, false)
	})
}

// A standalone empty page has no room header to prove membership.
// Check access before falling back from a missing permalink.
func (h History) readPage(ctx context.Context, db sqlite.DB, hasHeader bool) ([]Post, error) {
	posts, err := h.page(ctx, db)
	if err != nil || len(posts) != 0 || h.Before != 0 || h.After != 0 {
		return posts, err
	}
	if !hasHeader {
		ok, err := Member(ctx, db, h.Viewer, h.Room)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, sql.ErrNoRows
		}
	}
	if len(h.Around) != 0 {
		h.Around = nil
		return h.page(ctx, db)
	}
	return posts, nil
}

const HistoryPageSize = 40

// Browser and bot pages share one cursor order. A bot asks for an extra
// row to determine whether to offer a continuation link.
func (h History) window(ctx context.Context, db sqlite.DB, query string, limit int) (*sql.Rows, error) {
	args := []any{h.Viewer, h.Room}
	order := " ORDER BY m.created_at DESC,m.id DESC LIMIT ?"
	if cursor := cmp.Or(h.After, h.Before); cursor != 0 {
		op := "<"
		if h.After != 0 {
			op = ">"
			order = " ORDER BY m.created_at,m.id LIMIT ?"
		}
		query += " AND (m.created_at,m.id) " + op + " (SELECT created_at,id FROM messages WHERE room_id=?2 AND id=?)"
		args = append(args, cursor)
	}
	return db.QueryContext(ctx, query+order, append(args, limit)...)
}

// A nonempty range proves the cursor exists in this room. At the end
// of the range distinguish an empty page from a missing or foreign cursor.
func (h History) checkCursor(ctx context.Context, db sqlite.DB) error {
	var one int
	return sqlite.ScanRow(ctx, db, "SELECT 1 FROM messages m"+historyMembership+" AND m.id=?",
		[]any{h.Viewer, h.Room, cmp.Or(h.After, h.Before)}, &one)
}

func (h History) page(ctx context.Context, db sqlite.DB) ([]Post, error) {
	var rows *sql.Rows
	var err error
	if len(h.Around) != 0 {
		var ids []byte
		ids, err = json.Marshal(h.Around)
		if err != nil {
			return nil, err
		}
		rows, err = db.QueryContext(ctx, around, h.Viewer, h.Room, string(ids), HistoryPageSize)
	} else {
		rows, err = h.window(ctx, db, historyFields+historyAccess, HistoryPageSize)
	}
	if err != nil {
		return nil, err
	}
	posts, sources, err := readPosts(rows)
	if err != nil {
		return nil, err
	}
	if len(posts) == 0 {
		if h.Before != 0 || h.After != 0 {
			return nil, h.checkCursor(ctx, db)
		}
		return posts, nil
	}
	err = presentPosts(ctx, db, h.Viewer, posts, sources, h.Host)
	if h.After == 0 && len(h.Around) == 0 {
		slices.Reverse(posts)
	}
	return posts, err
}

// Resolve attachments in each post's room, then expand shortcodes for
// the whole page.
func presentPosts(ctx context.Context, db sqlite.DB, viewer int64, posts []Post, sources []string, host string) error {
	bodies, err := attachments{host: host, stored: true, cards: posts}.pageBodies(ctx, db, func(i int) int64 { return posts[i].RoomID }, sources)
	if err != nil {
		return err
	}
	for i := range posts {
		posts[i].Body = bodies[i].content
	}
	return loadBoostsAndEmoji(ctx, db, viewer, posts)
}

// MessageRef always resolves through the viewer's active room membership.
type MessageRef struct {
	Host     string
	Room, ID int64
	Viewer   accounts.Viewer
}

type MessageDetail struct {
	Post          Post
	HasEmoji      bool
	CanAdminister bool
	Editor        string
}

const editPermission = `m.creator_id=viewer.id OR (? AND viewer.role='administrator')`
const viewerScope = `
 JOIN memberships a ON a.room_id=m.room_id
 JOIN users viewer ON viewer.id=a.user_id AND viewer.status='active'
 WHERE m.room_id=? AND m.id=? AND viewer.id=?`

func (ref MessageRef) viewerArgs() []any {
	return []any{ref.Viewer.Administrator, ref.Room, ref.ID, ref.Viewer.UserID}
}

// CanEdit checks access before processing a submission. The write checks
// again under the writer lock in case privileges changed during the upload.
func (ref MessageRef) CanEdit(ctx context.Context, db sqlite.DB) (bool, error) {
	const query = "SELECT " + editPermission + " FROM messages m" + viewerScope
	var allowed bool
	err := sqlite.ScanRow(ctx, db, query, ref.viewerArgs(), &allowed)
	return allowed, err
}

func (ref MessageRef) lookup(ctx context.Context, db sqlite.DB) (MessageDetail, string, error) {
	const query = postFields + "," + editPermission + `, EXISTS(SELECT 1 FROM custom_emojis)
 FROM messages m LEFT JOIN message_files f ON f.message_id=m.id JOIN users u ON u.id=m.creator_id` + accounts.AvatarJoins + viewerScope
	var row postRow
	var allowed, hasEmoji bool
	err := sqlite.ScanRow(ctx, db, query, ref.viewerArgs(), append(row.fields(&allowed), &hasEmoji)...)
	if err != nil {
		return MessageDetail{}, "", err
	}
	post, err := row.post()
	return MessageDetail{Post: post, CanAdminister: allowed, HasEmoji: hasEmoji}, row.source, err
}

// Find returns the authorized card with ErrBody when only the stored
// text is unreadable. Callers that need the actual body must reject it.
func (ref MessageRef) Find(ctx context.Context, db *sql.DB) (MessageDetail, error) {
	detail, err := sqlite.Snapshot(ctx, db, func(db sqlite.DB) (MessageDetail, error) {
		detail, source, err := ref.lookup(ctx, db)
		if err != nil {
			return MessageDetail{}, err
		}
		posts := []Post{detail.Post}
		err = presentPosts(ctx, db, ref.Viewer.UserID, posts, []string{source}, ref.Host)
		detail.Post = posts[0]
		return detail, err
	})
	if err == nil && detail.Post.Unreadable {
		return detail, ErrBody
	}
	return detail, err
}

// Editor checks permission before reading rich text. File messages offer
// only a delete button, even if an imported caption cannot be rendered.
func (ref MessageRef) Editor(ctx context.Context, db *sql.DB) (MessageDetail, error) {
	return sqlite.Snapshot(ctx, db, func(db sqlite.DB) (MessageDetail, error) {
		detail, source, err := ref.lookup(ctx, db)
		if err != nil {
			return MessageDetail{}, err
		}
		if !detail.CanAdminister {
			return MessageDetail{}, accounts.ErrForbidden
		}
		if detail.Post.Filename != "" {
			return detail, nil
		}
		a := attachments{host: ref.Host, stored: true, cards: []Post{detail.Post}}.withMedia()
		bodies, err := a.resolve(ctx, db, func(int) int64 { return ref.Room }, []string{source})
		if err != nil {
			return MessageDetail{}, err
		}
		if a.cards[0].Unreadable {
			detail.Post = a.cards[0]
			return detail, nil
		}
		editor, err := bodies[0].editable()
		detail.Editor = string(editor.HTML)
		return detail, err
	})
}

func (ref MessageRef) Update(ctx context.Context, db sqlite.DB, d Draft, render ReplacePost) ([]byte, error) {
	file, err := d.attachment()
	if err != nil {
		return nil, err
	}
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) ([]byte, error) {
		edit, err := ref.update(ctx, tx, d, file, render)
		return edit.payload, err
	})
}

type messageEdit struct {
	post    Post
	payload []byte
}

// A replacement renders only the new presentation. An unreadable import
// can still be repaired, and boosts stay in their own frame.
func (ref MessageRef) update(ctx context.Context, tx *sqlite.Tx, d Draft, file MessageFile, render ReplacePost) (messageEdit, error) {
	detail, source, err := ref.lookup(ctx, tx)
	if err != nil {
		return messageEdit{}, err
	}
	if !detail.CanAdminister {
		return messageEdit{}, accounts.ErrForbidden
	}
	p := detail.Post
	if d.Detach || file.Filename != "" {
		if err := d.replaceFile(ctx, tx, &p, &file); err != nil {
			return messageEdit{}, err
		}
	}
	keepCaption := d.Body == "" && !d.ClearCaption
	if d.Detach && keepCaption {
		d.Body = source
	}
	if file.Filename != "" && keepCaption {
		bodies, err := messageBodies(ctx, tx, ref.Room, []string{source}, ref.Host)
		if err != nil {
			return messageEdit{}, err
		}
		p.Body = bodies[0].content
		// The rename trigger handles empty strings. Restored markup can
		// also be blank once rendered, without changing the stored source.
		if source != "" && p.Body.ordinary && strings.TrimSpace(p.Body.Text) == "" {
			if err := indexMessage(ctx, tx, p.ID, "", p.Filename); err != nil {
				return messageEdit{}, err
			}
		}
	} else {
		body, err := d.prepareBody(ctx, tx, ref.Room, p.Filename, ref.Host)
		if err != nil {
			return messageEdit{}, err
		}
		p.Body = body.display
		if _, err := Messages.Where(Messages.ID.Eq(p.ID)).UpdateAll(ctx, tx, Messages.Body.Set(body.markup)); err != nil {
			return messageEdit{}, err
		}
		if err := indexMessage(ctx, tx, p.ID, body.indexText, p.Filename); err != nil {
			return messageEdit{}, err
		}
	}
	payload, err := render(p)
	if err != nil {
		return messageEdit{}, err
	}
	return messageEdit{p, payload}, broadcastChange(ctx, tx, ref.Room, payload)
}

func (ref MessageRef) Destroy(ctx context.Context, db sqlite.DB, render RemovePost) ([]byte, error) {
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) ([]byte, error) {
		return ref.destroy(ctx, tx, render)
	})
}

func (ref MessageRef) destroy(ctx context.Context, tx *sqlite.Tx, render RemovePost) ([]byte, error) {
	allowed, err := ref.CanEdit(ctx, tx)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, accounts.ErrForbidden
	}
	n, err := Messages.Where(Messages.ID.Eq(ref.ID), Messages.RoomID.Eq(ref.Room)).DeleteAll(ctx, tx)
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, sql.ErrNoRows
	}
	payload, err := render(ref.ID)
	if err != nil {
		return nil, err
	}
	return payload, broadcastChange(ctx, tx, ref.Room, payload)
}

// Only direct conversations are sorted by recent activity.
func broadcastChange(ctx context.Context, tx *sqlite.Tx, room int64, payload []byte) error {
	if _, err := Rooms.Where(Rooms.ID.Eq(room), Rooms.Type.Eq(Direct)).UpdateAll(ctx, tx, Rooms.UpdatedAt.Set(time.Now().UnixMicro())); err != nil {
		return err
	}
	_, err := (cable.SQLite{DB: tx}).Broadcast(ctx, Topic(room), payload)
	return err
}

// Keep the signing key and unrendered source out of the view and Cable payload.
type postRow struct {
	Post
	source string
	photo  accounts.AvatarLink
}

func (r *postRow) fields(last any) []any {
	return []any{&r.ID, &r.RoomID, &r.source, &r.ClientID, &r.Author, &r.AuthorBio, &r.CreatorID, &r.Filename, &r.MediaType,
		&r.HasPreview, &r.PreviewWidth, &r.PreviewHeight, &r.HasPlayback, &r.Duration, &r.FileID, &r.CreatedAt, &r.photo.Secret, &r.photo.Version, last}
}

func (r *postRow) post() (Post, error) {
	var err error
	r.Avatar, err = r.photo.Path(r.CreatorID, r.Author)
	return r.Post, err
}

func readPosts(rows *sql.Rows) ([]Post, []string, error) {
	defer rows.Close()
	var posts []Post
	var sources []string
	for rows.Next() {
		var row postRow
		if err := rows.Scan(row.fields(&row.RoomName)...); err != nil {
			return nil, nil, err
		}
		p, err := row.post()
		if err != nil {
			return nil, nil, err
		}
		sources = append(sources, row.source)
		posts = append(posts, p)
	}
	return posts, sources, rows.Err()
}
