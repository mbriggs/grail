package domain

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/mbriggs/grail/cable"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/richtext"
	"github.com/mbriggs/grail/storage"
)

type Body struct {
	richtext.Content
	OnlyEmoji bool
}

// Origin identifies a message in a cross-room search result.
type Origin struct {
	RoomName, Avatar string
	SentAt           int64
}

type Post struct {
	Origin                      *Origin
	ID, RoomID, CreatorID       int64
	Author, ClientID            string
	Body                        Body
	Filename, MediaType, FileID string
	HasPreview, HasPlayback     bool
	Boosts                      []*Reaction
}

func Topic(room int64) string { return "room:" + strconv.FormatInt(room, 10) + ":messages" }

func activeMember(ctx context.Context, tx *sqlite.Tx, room, user int64) (string, bool, error) {
	var name string
	var direct bool
	err := tx.QueryRowContext(ctx, `SELECT u.name,r.type='Rooms::Direct' FROM memberships m JOIN users u ON u.id=m.user_id JOIN rooms r ON r.id=m.room_id
 WHERE m.room_id=? AND m.user_id=? AND u.status='active'`, room, user).Scan(&name, &direct)
	return name, direct, err
}

type Draft struct {
	Body            string
	ClientMessageID string
	File            *storage.Upload
	Limit           int64
}

// Publish renders once inside the transaction so a failed render or
// broadcast cannot leave a committed message missing from the stream.
func (d Draft) Publish(ctx context.Context, db *sql.DB, room, user int64, render func(Post) ([]byte, error)) ([]byte, error) {
	return d.publish(ctx, db, room, user, "", render)
}

// PublishAsBot rechecks the presented key after file preparation under
// the same writer lock as membership, insertion and broadcast.
func (d Draft) PublishAsBot(ctx context.Context, db *sql.DB, room int64, key string, render func(Post) ([]byte, error)) (int64, error) {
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

func (d Draft) publish(ctx context.Context, db *sql.DB, room, user int64, key string, render func(Post) ([]byte, error)) ([]byte, error) {
	file, err := d.attachment()
	if err != nil {
		return nil, err
	}
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) ([]byte, error) {
		if user == 0 {
			bot, err := AuthenticateBot(ctx, tx, key)
			if err != nil {
				return nil, err
			}
			user = bot
		}
		return d.insert(ctx, tx, room, user, file, true, render)
	})
}

func (d Draft) insert(ctx context.Context, tx *sqlite.Tx, room, user int64, file MessageFile, notifyBots bool, render func(Post) ([]byte, error)) ([]byte, error) {
	clientID := d.ClientMessageID
	if clientID == "" {
		clientID = rand.Text()
	}
	author, direct, err := activeMember(ctx, tx, room, user)
	if err != nil {
		return nil, err
	}
	var body preparedBody
	if d.Body != "" || file.Filename == "" {
		body, err = prepareBody(ctx, tx, room, d.Body)
		// A webhook acknowledgement may be empty after sanitization.
		// Consume it before any writes so the worker won't repeat the POST.
		if !notifyBots && err == ErrBody {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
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
	payload, err := render(Post{ID: m.ID, RoomID: room, CreatorID: user, Author: author, ClientID: clientID, Body: body.display, FileID: file.FileID, Filename: file.Filename, MediaType: file.MediaType, HasPreview: file.Preview != nil})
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
	Host                  string
	Room, Viewer          int64
	Before, After, Around int64
}

const postFields = `SELECT m.id,m.room_id,m.body,m.client_message_id,u.name,m.creator_id,coalesce(f.filename,''),coalesce(f.media_type,''),f.preview IS NOT NULL,f.playable_size IS NOT NULL,coalesce(f.file_id,'')`
const historyFields = postFields + " FROM messages m"
const historyAccess = ` LEFT JOIN message_files f ON f.message_id=m.id JOIN users u ON u.id=m.creator_id
 JOIN memberships a ON a.room_id=m.room_id AND a.user_id=?
 WHERE m.room_id=?`

// Include the anchor on the forward side. Each side reads a bounded
// range of messages_room in the same snapshot. NOT INDEXED forces
// outer primary-key lookups rather than walking the room in sort order.
const around = historyFields + " NOT INDEXED" + historyAccess + ` AND m.id IN (
 SELECT id FROM (SELECT id FROM messages WHERE room_id=?2
 AND (created_at,id)<(SELECT created_at,id FROM messages WHERE room_id=?2 AND id=?3)
 ORDER BY created_at DESC,id DESC LIMIT 40)
 UNION ALL
 SELECT id FROM (SELECT id FROM messages WHERE room_id=?2
 AND (created_at,id)>=(SELECT created_at,id FROM messages WHERE room_id=?2 AND id=?3)
 ORDER BY created_at,id LIMIT 41)
) ORDER BY m.created_at,m.id`

func (h History) Page(ctx context.Context, db *sql.DB) ([]Post, error) {
	return sqlite.Snapshot(ctx, db, func(db sqlite.DB) ([]Post, error) {
		posts, err := h.page(ctx, db)
		if err == nil && len(posts) == 0 && h.Around != 0 {
			// A stale permalink opens the latest page, as in RoomsController.
			h.Around = 0
			return h.page(ctx, db)
		}
		return posts, err
	})
}

const pageSize = 40

// Browser and bot pages share one cursor order. A bot asks for an extra
// row to determine whether to offer a continuation link.
func (h History) window(ctx context.Context, db sqlite.DB, query string, limit int) (*sql.Rows, error) {
	args := []any{h.Viewer, h.Room}
	order := " ORDER BY m.created_at DESC,m.id DESC LIMIT ?"
	if h.Before != 0 || h.After != 0 {
		cursor, op := h.Before, "<"
		if h.After != 0 {
			cursor, op = h.After, ">"
			order = " ORDER BY m.created_at,m.id LIMIT ?"
		}
		var stamp int64
		err := sqlite.ScanRow(ctx, db, `SELECT m.created_at FROM messages m
 JOIN memberships a ON a.room_id=m.room_id AND a.user_id=?
 WHERE m.room_id=? AND m.id=?`, []any{h.Viewer, h.Room, cursor}, &stamp)
		if err != nil {
			return nil, err
		}
		query += " AND (m.created_at,m.id) " + op + " (?,?)"
		args = append(args, stamp, cursor)
	}

	return db.QueryContext(ctx, query+order, append(args, limit)...)
}

func (h History) page(ctx context.Context, db sqlite.DB) ([]Post, error) {
	var rows *sql.Rows
	var err error
	if h.Around != 0 {
		rows, err = db.QueryContext(ctx, around, h.Viewer, h.Room, h.Around)
	} else {
		rows, err = h.window(ctx, db, historyFields+historyAccess, pageSize)
	}
	if err != nil {
		return nil, err
	}
	posts, sources, err := readPosts(rows, false)
	if err != nil {
		return nil, err
	}
	if len(posts) == 0 {
		ok, err := Member(ctx, db, h.Viewer, h.Room)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, sql.ErrNoRows
		}
	}
	bodies, err := messageBodies(ctx, db, h.Room, sources, h.Host)
	if err != nil {
		return nil, err
	}
	for i := range posts {
		posts[i].Body = bodies[i].content
	}
	if h.After == 0 && h.Around == 0 {
		slices.Reverse(posts)
	}
	return posts, loadBoosts(ctx, db, h.Viewer, posts)
}

// MessageRef always resolves through the viewer's active room membership.
type MessageRef struct {
	Host             string
	Room, ID, Viewer int64
}

type MessageDetail struct {
	Post          Post
	CanAdminister bool
	Editor        string
}

func (ref MessageRef) Find(ctx context.Context, db *sql.DB) (MessageDetail, error) {
	return sqlite.Snapshot(ctx, db, func(db sqlite.DB) (MessageDetail, error) { return ref.find(ctx, db) })
}

func (ref MessageRef) find(ctx context.Context, db sqlite.DB) (MessageDetail, error) {
	p := Post{ID: ref.ID, RoomID: ref.Room}
	var body string
	var allowed bool
	err := sqlite.ScanRow(ctx, db, `SELECT m.body,m.client_message_id,author.name,m.creator_id,
 m.creator_id=viewer.id OR viewer.role='administrator',coalesce(f.filename,''),coalesce(f.media_type,''),f.preview IS NOT NULL,f.playable_size IS NOT NULL,coalesce(f.file_id,'')
 FROM messages m LEFT JOIN message_files f ON f.message_id=m.id JOIN users author ON author.id=m.creator_id
 JOIN memberships a ON a.room_id=m.room_id
 JOIN users viewer ON viewer.id=a.user_id AND viewer.status='active'
 WHERE m.room_id=? AND m.id=? AND viewer.id=?`, []any{ref.Room, ref.ID, ref.Viewer}, &body, &p.ClientID, &p.Author, &p.CreatorID, &allowed, &p.Filename, &p.MediaType, &p.HasPreview, &p.HasPlayback, &p.FileID)
	if err != nil {
		return MessageDetail{}, err
	}
	bodies, err := messageBodies(ctx, db, ref.Room, []string{body}, ref.Host)
	if err != nil {
		return MessageDetail{}, err
	}
	p.Body = bodies[0].content
	posts := []Post{p}
	if err := loadBoosts(ctx, db, ref.Viewer, posts); err != nil {
		return MessageDetail{}, err
	}
	detail := MessageDetail{Post: posts[0], CanAdminister: allowed}
	if allowed {
		var editor richtext.Content
		editor, err = bodies[0].editable()
		detail.Editor = string(editor.HTML)
	}
	return detail, err
}

var ErrForbidden = errors.New("operation forbidden")

func (ref MessageRef) Update(ctx context.Context, db *sql.DB, input string, render func(Post) ([]byte, error)) ([]byte, error) {
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) ([]byte, error) {
		return ref.update(ctx, tx, Draft{Body: input}, MessageFile{}, render)
	})
}

func (ref MessageRef) update(ctx context.Context, tx *sqlite.Tx, d Draft, file MessageFile, render func(Post) ([]byte, error)) ([]byte, error) {
	return ref.change(ctx, tx, func(p Post) ([]byte, error) {
		if file.Filename != "" {
			if err := d.replaceFile(ctx, tx, &p, &file); err != nil {
				return nil, err
			}
		} else {
			body, err := prepareBody(ctx, tx, ref.Room, d.Body)
			if err != nil {
				return nil, err
			}
			p.Body = body.display
			if _, err := Messages.Where(Messages.ID.Eq(p.ID)).UpdateAll(ctx, tx, Messages.Body.Set(body.markup)); err != nil {
				return nil, err
			}
			if err := indexMessage(ctx, tx, p.ID, body.indexText, p.Filename); err != nil {
				return nil, err
			}
		}
		return render(p)
	})
}

func (ref MessageRef) Destroy(ctx context.Context, db *sql.DB, render func(Post) ([]byte, error)) ([]byte, error) {
	return sqlite.Transaction(ctx, db, func(tx *sqlite.Tx) ([]byte, error) {
		return ref.destroy(ctx, tx, render)
	})
}

func (ref MessageRef) destroy(ctx context.Context, tx *sqlite.Tx, render func(Post) ([]byte, error)) ([]byte, error) {
	return ref.change(ctx, tx, func(p Post) ([]byte, error) {
		if _, err := Messages.Where(Messages.ID.Eq(p.ID)).DeleteAll(ctx, tx); err != nil {
			return nil, err
		}
		return render(p)
	})
}

func (ref MessageRef) change(ctx context.Context, tx *sqlite.Tx, write func(Post) ([]byte, error)) ([]byte, error) {
	detail, err := ref.find(ctx, tx)
	if err != nil {
		return nil, err
	}
	if !detail.CanAdminister {
		return nil, ErrForbidden
	}
	payload, err := write(detail.Post)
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

func readPosts(rows *sql.Rows, withOrigin bool) ([]Post, []string, error) {
	defer rows.Close()
	var posts []Post
	var sources []string
	for rows.Next() {
		var p Post
		var body string
		fields := []any{&p.ID, &p.RoomID, &body, &p.ClientID, &p.Author, &p.CreatorID, &p.Filename, &p.MediaType, &p.HasPreview, &p.HasPlayback, &p.FileID}
		var avatar avatarLink
		if withOrigin {
			p.Origin = &Origin{}
			fields = append(fields, &p.Origin.RoomName, &p.Origin.SentAt, &avatar.secret, &avatar.version)
		}
		if err := rows.Scan(fields...); err != nil {
			return nil, nil, err
		}
		if withOrigin {
			path, err := avatar.path(p.CreatorID, p.Author)
			if err != nil {
				return nil, nil, err
			}
			p.Origin.Avatar = path
		}
		sources = append(sources, body)
		posts = append(posts, p)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return posts, sources, nil
}
