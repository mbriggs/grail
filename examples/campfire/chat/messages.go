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

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/examples/campfire/internal/events"
	"github.com/mbriggs/grail/examples/campfire/internal/rendercache"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/report"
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
var presentations = rendercache.New()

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
	RoomName, Avatar            string
	Filename, MediaType, FileID string
	Author, AuthorBio, ClientID string
	Body                        Body
	Boosts                      []*Reaction
	ID, RoomID, CreatorID       int64
	PreviewWidth, PreviewHeight int64
	Duration                    float64
	CreatedAt                   int64
	Unreadable                  bool
	HasPreview, HasPlayback     bool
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

type Draft struct {
	File            *storage.Upload
	Host            string // Request host for preview links on new posts.
	Body            string
	ClientMessageID string
	Limit           int64
	Detach          bool
	ClearCaption    bool // A file-only edit otherwise keeps its caption.
}

type AppendPost func(Post) ([]byte, error)
type ReplacePost func(Post) ([]byte, error)

// RemovePost targets the message ID even if its content can no longer render.
type RemovePost func(int64) ([]byte, error)

// Publish renders once inside the transaction so a failed render or
// broadcast cannot leave a committed message missing from the stream.
func (d Draft) Publish(ctx context.Context, store events.Store, room, user int64, render AppendPost) ([]byte, error) {
	if user == 0 {
		return nil, accounts.ErrUnauthorized
	}
	file, err := d.attachment()
	if err != nil {
		return nil, err
	}
	return record.Transaction(ctx, store.DB, func(tx record.Tx) ([]byte, error) {
		change, err := d.insert(ctx, store.In(tx), room, user, file, true, render)
		return change.payload, err
	})
}

func (d Draft) insert(ctx context.Context, w events.Write, room, user int64, file MessageFile, notifyBots bool, render AppendPost) (renderedPost, error) {
	tx := w.Tx
	clientID := d.ClientMessageID
	if clientID == "" {
		clientID = rand.Text()
	}
	member, err := postingMember(ctx, tx, room, user)
	if err != nil {
		return renderedPost{}, err
	}
	author, bio, direct := member.Name, member.Bio, member.Direct
	photo := accounts.NewAvatarLink(member.Secret, member.Version)
	body, err := d.prepareBody(ctx, tx, room, file.Filename, d.Host)
	// Consume empty webhook acknowledgements before any writes.
	if !notifyBots && report.IsOnly(err, ErrBody) {
		return renderedPost{}, nil
	}
	if err != nil {
		return renderedPost{}, err
	}
	m, err := d.persist(ctx, tx, room, user, clientID, time.Now().UnixMicro(), body, &file)
	if err != nil {
		return renderedPost{}, err
	}
	if markUnreadErr := m.markUnread(ctx, w, direct); markUnreadErr != nil {
		return renderedPost{}, markUnreadErr
	}
	if enqueuePushErr := m.enqueuePush(ctx, tx); enqueuePushErr != nil {
		return renderedPost{}, enqueuePushErr
	}
	if notifyBots && (direct || len(body.refs) > 0) {
		if enqueueWebhooksErr := m.enqueueWebhooks(ctx, tx, direct, body.refs); enqueueWebhooksErr != nil {
			return renderedPost{}, enqueueWebhooksErr
		}
	}
	avatar, err := photo.Path(user, author)
	if err != nil {
		return renderedPost{}, err
	}
	post := Post{
		ID: m.ID, RoomID: room, CreatorID: user, Author: author, Avatar: avatar, CreatedAt: m.CreatedAt,
		AuthorBio: bio, ClientID: clientID, Body: body.display,
	}
	post.setFile(&file)
	return post.broadcast(ctx, w, render)
}

// Live posts and backdated imports share storage and indexing. Only live
// posts mark rooms unread and schedule notifications.
func (d Draft) persist(ctx context.Context, tx record.Tx, room, user int64, clientID string, created int64, body preparedBody, file *MessageFile) (Message, error) {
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
	Around        []int64 // First surviving post in reading order, or a single permalink.
	Room, Viewer  int64
	Before, After int64
}

func (h History) Page(ctx context.Context, db record.DB) ([]Post, error) {
	return sqlite.Snapshot(ctx, db, func(db record.DB) ([]Post, error) {
		return h.readPage(ctx, db, false)
	})
}

// A standalone empty page has no room header to prove membership.
// Check access before falling back from a missing permalink.
func (h History) readPage(ctx context.Context, db record.DB, hasHeader bool) ([]Post, error) {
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

// A ban retains memberships. Each query checks the viewer and their
// membership in the same snapshot as the messages.
func (h History) window(ctx context.Context, db record.DB) ([]postRow, error) {
	switch {
	case len(h.Around) > 0:
		return aroundPosts(ctx, db, h.Viewer, h.Room, h.Around, HistoryPageSize)
	case h.After != 0:
		return afterPosts(ctx, db, h.Viewer, h.Room, h.After, HistoryPageSize)
	case h.Before != 0:
		return beforePosts(ctx, db, h.Viewer, h.Room, h.Before, HistoryPageSize)
	default:
		return latestPosts(ctx, db, h.Viewer, h.Room, HistoryPageSize)
	}
}

// A nonempty range proves the cursor exists in this room. At the end
// of the range distinguish an empty page from a missing or foreign cursor.
func (h History) checkCursor(ctx context.Context, db record.DB) error {
	_, err := checkMessageCursor(ctx, db, h.Viewer, h.Room, cmp.Or(h.After, h.Before))
	return err
}

func (h History) page(ctx context.Context, db record.DB) ([]Post, error) {
	posts, sources, err := readPosts(h.window(ctx, db))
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
func presentPosts(ctx context.Context, db record.DB, viewer int64, posts []Post, sources []string, host string) error {
	bodies, err := attachments{host: host, cards: posts}.pageBodies(ctx, db, func(i int) int64 { return posts[i].RoomID }, sources)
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
	Viewer   accounts.Viewer
	Room, ID int64
}

type MessageDetail struct {
	Editor        string
	Post          Post
	HasEmoji      bool
	CanAdminister bool
}

// CanEdit checks access before processing a submission. The write checks
// again under the writer lock in case privileges changed during the upload.
func (ref MessageRef) CanEdit(ctx context.Context, db record.DB) (bool, error) {
	return editAllowed(ctx, db, ref.Viewer.UserID, ref.Room, ref.ID, ref.Viewer.Administrator)
}

func (ref MessageRef) lookup(ctx context.Context, db record.DB) (MessageDetail, string, error) {
	row, err := messageCard(ctx, db, ref.Viewer.UserID, ref.Room, ref.ID, ref.Viewer.Administrator)
	if err != nil {
		return MessageDetail{}, "", err
	}
	post, err := row.post()
	return MessageDetail{Post: post, CanAdminister: row.Allowed, HasEmoji: row.HasEmoji}, row.Body, err
}

// Find returns the authorized card with ErrBody when only the stored
// text is unreadable. Callers that need the actual body must reject it.
func (ref MessageRef) Find(ctx context.Context, db record.DB) (MessageDetail, error) {
	detail, err := ref.Card(ctx, db)
	if err == nil && detail.Post.Unreadable {
		return detail, ErrBody
	}
	return detail, err
}

// Card preserves an authorized message with an unreadable-text placeholder.
// Call Find when the caller requires a readable body.
func (ref MessageRef) Card(ctx context.Context, db record.DB) (MessageDetail, error) {
	return sqlite.Snapshot(ctx, db, func(records record.DB) (MessageDetail, error) {
		detail, source, err := ref.lookup(ctx, records)
		if err != nil {
			return MessageDetail{}, err
		}
		posts := []Post{detail.Post}
		err = presentPosts(ctx, records, ref.Viewer.UserID, posts, []string{source}, ref.Host)
		detail.Post = posts[0]
		return detail, err
	})
}

// Editor checks permission before reading rich text. File messages offer
// only a delete button, even if an imported caption cannot be rendered.
func (ref MessageRef) Editor(ctx context.Context, db record.DB) (MessageDetail, error) {
	return sqlite.Snapshot(ctx, db, func(records record.DB) (MessageDetail, error) {
		detail, source, err := ref.lookup(ctx, records)
		if err != nil {
			return MessageDetail{}, err
		}
		if !detail.CanAdminister {
			return MessageDetail{}, accounts.ErrForbidden
		}
		if detail.Post.Filename != "" {
			return detail, nil
		}
		a := attachments{host: ref.Host, cards: []Post{detail.Post}}.withMedia()
		bodies, err := a.resolve(ctx, records, func(int) int64 { return ref.Room }, []string{source})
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

func (ref MessageRef) Update(ctx context.Context, store events.Store, d Draft, render ReplacePost) ([]byte, error) {
	file, err := d.attachment()
	if err != nil {
		return nil, err
	}
	return record.Transaction(ctx, store.DB, func(tx record.Tx) ([]byte, error) {
		edit, err := ref.update(ctx, store.In(tx), d, file, render)
		return edit.payload, err
	})
}

type renderedPost struct {
	payload []byte
	post    Post
}

// A replacement renders only the new presentation. An unreadable import
// can still be repaired, and boosts stay in their own frame.
func (d Draft) keepCaption() bool {
	return d.Body == "" && !d.ClearCaption
}

func (ref MessageRef) update(ctx context.Context, w events.Write, d Draft, file MessageFile, render ReplacePost) (renderedPost, error) {
	tx := w.Tx
	detail, source, err := ref.lookup(ctx, tx)
	if err != nil {
		return renderedPost{}, err
	}
	if !detail.CanAdminister {
		return renderedPost{}, accounts.ErrForbidden
	}
	p := detail.Post
	if d.Detach || file.Filename != "" {
		if err := d.replaceFile(ctx, tx, &p, &file); err != nil {
			return renderedPost{}, err
		}
	}
	keepCaption := d.keepCaption()
	if d.Detach && keepCaption {
		d.Body = source
	}
	if file.Filename != "" && keepCaption {
		if err := ref.restoreCaption(ctx, tx, &p, source); err != nil {
			return renderedPost{}, err
		}
	} else {
		body, err := d.prepareBody(ctx, tx, ref.Room, p.Filename, ref.Host)
		if err != nil {
			return renderedPost{}, err
		}
		p.Body = body.display
		if _, err := Messages.Where(Messages.ID.Eq(p.ID)).UpdateAll(ctx, tx, Messages.Body.Set(body.markup)); err != nil {
			return renderedPost{}, err
		}
		if err := indexMessage(ctx, tx, p.ID, body.indexText, p.Filename); err != nil {
			return renderedPost{}, err
		}
	}
	return p.broadcast(ctx, w, render)
}

func (p Post) broadcast(ctx context.Context, w events.Write, render func(Post) ([]byte, error)) (renderedPost, error) {
	payload, err := render(p)
	if err != nil {
		return renderedPost{}, err
	}
	return renderedPost{post: p, payload: payload}, broadcastChange(ctx, w, p.RoomID, payload)
}

func (ref MessageRef) Destroy(ctx context.Context, store events.Store, render RemovePost) ([]byte, error) {
	return record.Transaction(ctx, store.DB, func(tx record.Tx) ([]byte, error) {
		return ref.destroy(ctx, store.In(tx), render)
	})
}

func (ref MessageRef) destroy(ctx context.Context, w events.Write, render RemovePost) ([]byte, error) {
	tx := w.Tx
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
	return payload, broadcastChange(ctx, w, ref.Room, payload)
}

// Only direct conversations are sorted by recent activity.
func broadcastChange(ctx context.Context, w events.Write, room int64, payload []byte) error {
	tx := w.Tx
	if _, err := Rooms.Where(Rooms.ID.Eq(room), Rooms.Type.Eq(Direct)).UpdateAll(ctx, tx, Rooms.UpdatedAt.Set(time.Now().UnixMicro())); err != nil {
		return err
	}
	_, err := w.Log().Broadcast(ctx, Topic(room), payload)
	return err
}

// Keep the signing key and unrendered source out of the view and Cable payload.
type postRow struct {
	Version                                     *int64
	Filename, MediaType, FileID                 string
	Body, ClientID, Author, AuthorBio, RoomName string
	Secret                                      []byte
	ID, RoomID, CreatorID, CreatedAt            int64
	PreviewWidth, PreviewHeight                 int64
	Duration                                    float64
	HasPreview, HasPlayback, Allowed, HasEmoji  bool
}

func (r postRow) post() (Post, error) {
	avatar, err := accounts.NewAvatarLink(r.Secret, r.Version).Path(r.CreatorID, r.Author)
	if err != nil {
		return Post{}, err
	}
	return Post{ID: r.ID, RoomID: r.RoomID, CreatorID: r.CreatorID, CreatedAt: r.CreatedAt,
		ClientID: r.ClientID, Author: r.Author, AuthorBio: r.AuthorBio, Avatar: avatar, RoomName: r.RoomName,
		Filename: r.Filename, MediaType: r.MediaType, FileID: r.FileID, HasPreview: r.HasPreview, HasPlayback: r.HasPlayback,
		PreviewWidth: r.PreviewWidth, PreviewHeight: r.PreviewHeight, Duration: r.Duration}, nil
}

func readPosts(rows []postRow, err error) ([]Post, []string, error) {
	if err != nil || len(rows) == 0 {
		return nil, nil, err
	}
	posts := make([]Post, len(rows))
	sources := make([]string, len(rows))
	for i, r := range rows {
		posts[i], err = r.post()
		if err != nil {
			return nil, nil, err
		}
		sources[i] = r.Body
	}
	return posts, sources, nil
}

func (ref MessageRef) restoreCaption(ctx context.Context, tx record.Tx, p *Post, source string) error {
	bodies, err := messageBodies(ctx, tx, ref.Room, []string{source}, ref.Host)
	if err != nil {
		return err
	}
	p.Body = bodies[0].content
	// The rename trigger handles empty strings. Restored markup can
	// also be blank once rendered, without changing the stored source.
	if source != "" && p.Body.ordinary && strings.TrimSpace(p.Body.Text) == "" {
		if err := indexMessage(ctx, tx, p.ID, "", p.Filename); err != nil {
			return err
		}
	}
	return nil
}
