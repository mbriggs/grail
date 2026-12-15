package chat

import (
	"crypto/rand"
	"io"
	"os"
	"reflect"
	"testing"

	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/record"
)

// Both paths compile the same projection and use pgx.RowToStructByName.
// The generated relation also captures the revision after scanning.
// Count the extra live struct and backing array bytes in the result,
// excluding allocator rounding and shared strings. No associations load.
func BenchmarkFullReads(b *testing.B) {
	db := testdb.Postgres(b, os.DirFS("../db/migrate"))
	ctx := b.Context()
	_, err := db.Exec(ctx, `
INSERT INTO users(name,email_address,password_digest) VALUES ('Ada','ada@example.org','unused');
INSERT INTO rooms(creator_id,name,kind) VALUES (1,'Test','open');
INSERT INTO messages(room_id,creator_id,body)
 SELECT 1,1,'The quick brown fox jumps over the lazy dog '||i FROM generate_series(1,50) AS i;`)
	if err != nil {
		b.Fatal(err)
	}
	_, err = db.Exec(ctx, `INSERT INTO message_files(message_id,original) VALUES (1,repeat('a',$1)::bytea)`, MaxFileSize)
	if err != nil {
		b.Fatal(err)
	}
	timeline := ascendingPage(Messages.Where(Messages.RoomID.Eq(1)))
	file := MessageFiles.Where(MessageFiles.MessageID.Eq(1))
	for _, mode := range []string{"tracked", "scan"} {
		b.Run("timeline/"+mode, func(b *testing.B) {
			b.ReportAllocs()
			var rows []Message
			var err error
			for b.Loop() {
				if mode == "tracked" {
					rows, err = timeline.All(ctx, db)
				} else {
					rows, err = record.Scan[Message](ctx, db, timeline.Query())
				}
				if err != nil || len(rows) != PageSize || rows[0].ID != 1 || rows[PageSize-1].ID != PageSize || rows[0].SearchDocument == nil {
					b.Fatalf("invalid page: %d rows, %v", len(rows), err)
				}
			}
			var retained uintptr
			for _, m := range rows {
				if (m.revision != nil) != (mode == "tracked") {
					b.Fatal("wrong tracking state")
				}
				if m.revision != nil {
					if m.revision.SearchDocument != nil || m.revision.Body != m.Body {
						b.Fatal("bad revision")
					}
					retained += reflect.TypeFor[Message]().Size()
				}
			}
			b.ReportMetric(float64(retained), "revision-B/page")
		})
		b.Run("file/"+mode, func(b *testing.B) {
			b.ReportAllocs()
			var rows []MessageFile
			var err error
			for b.Loop() {
				if mode == "tracked" {
					rows, err = file.All(ctx, db)
				} else {
					rows, err = record.Scan[MessageFile](ctx, db, file.Query())
				}
				if err != nil || len(rows) != 1 || len(rows[0].Original) != MaxFileSize || rows[0].Original[MaxFileSize-1] != 'a' {
					b.Fatalf("invalid file: %d rows, %v", len(rows), err)
				}
			}
			f := rows[0]
			f.Original[0] = 'x'
			var retained uintptr
			if mode == "tracked" {
				if f.revision == nil || f.revision.Original[0] != 'a' || !MessageFiles.Changes(f).Changed(MessageFiles.OriginalColumn) {
					b.Fatal("lost in-place edit")
				}
				retained = reflect.TypeFor[MessageFile]().Size() + uintptr(cap(f.revision.Original))
			} else if _, err := MessageFiles.Save(ctx, db, f); err == nil || f.revision != nil {
				b.Fatal("untracked file was writable")
			}
			b.ReportMetric(float64(retained), "revision-B/file")
		})
	}
}

// The avatar response only needs the bytes. Hold the payload fixed so
// the two reads compare materialization independently of image encoding.
func BenchmarkAvatarRead(b *testing.B) {
	db := testdb.Postgres(b, os.DirFS("../db/migrate"))
	ctx := b.Context()
	const size = 256 << 10
	_, err := db.Exec(ctx, `WITH owner AS (
 INSERT INTO users(name,email_address,password_digest) VALUES ('Ada','ada@example.org','unused') RETURNING id
 ) INSERT INTO avatars(user_id,data) SELECT id,repeat('x',$1)::bytea FROM owner`, size)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("find", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			a, err := Avatars.Find(ctx, db, 1)
			if err != nil || len(a.Data) != size || a.Data[size-1] != 'x' {
				b.Fatal(len(a.Data), err)
			}
		}
	})
	b.Run("pick", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			data, err := record.Pick(ctx, db, Avatars.Data.SelectFrom(Avatars.Where(Avatars.UserID.Eq(1))))
			if err != nil || len(data) != size || data[size-1] != 'x' {
				b.Fatal(len(data), err)
			}
		}
	})
}

// Compare the old single SELECT with a complete transfer and a seek near
// the end. Use high-entropy bytes to resemble already-compressed media.
func BenchmarkAttachment(b *testing.B) {
	ctx, db := b.Context(), testdb.Postgres(b, os.DirFS("../db/migrate"))
	_, err := db.Exec(ctx, `
INSERT INTO users(name,email_address,password_digest) VALUES ('Ada','ada@example.org','unused');
INSERT INTO rooms(creator_id,name,kind) VALUES (1,'Test','open');
INSERT INTO memberships(room_id,user_id) VALUES (1,1);
INSERT INTO messages(room_id,creator_id,body,filename) VALUES(1,1,'','data.bin');`)
	if err != nil {
		b.Fatal(err)
	}
	data := make([]byte, MaxFileSize)
	rand.Read(data)
	if _, err = db.Exec(ctx, "INSERT INTO message_files(message_id,original) VALUES (1,$1)", data); err != nil {
		b.Fatal(err)
	}
	for _, mode := range []string{"buffer", "stream", "tail"} {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			before := db.Stat().AcquireCount()
			for b.Loop() {
				if mode == "buffer" {
					var original []byte
					err := db.QueryRow(ctx, `SELECT f.original FROM messages m JOIN message_files f ON f.message_id=m.id JOIN memberships mm ON mm.room_id=m.room_id WHERE mm.user_id=$1 AND m.room_id=$2 AND m.id=$3`, 1, 1, 1).Scan(&original)
					if err != nil || len(original) != len(data) {
						b.Fatal(err)
					}
					continue
				}
				file, err := (User{ID: 1}).Attachment(ctx, db, 1, 1, false)
				if err != nil {
					b.Fatal(err)
				}
				want := int64(len(data))
				if mode == "tail" {
					want = 4096
					if _, err = file.Seek(-want, io.SeekEnd); err != nil {
						b.Fatal(err)
					}
				}
				if n, err := io.Copy(io.Discard, file); err != nil || n != want {
					b.Fatal(n, err)
				}
			}
			b.ReportMetric(float64(db.Stat().AcquireCount()-before)/float64(b.N), "queries/op")
		})
	}
}

// Exclude the initial scan and revision snapshot. Each check asks about
// one field while a second field holds the largest allowed payload.
func BenchmarkPendingEdits(b *testing.B) {
	b.Run("rename", func(b *testing.B) {
		emoji := CustomEmoji{ID: 1, Name: "tea", Image: make([]byte, MaxEmojiSize)}
		snapshotCustomEmoji(&emoji)
		emoji.Name = "cup"
		b.ReportAllocs()
		for b.Loop() {
			d := CustomEmojis.Changes(emoji)
			if !d.Changed(&CustomEmojis.Name) || d.Changed(&CustomEmojis.Image) {
				b.Fatal(d.Names())
			}
		}
	})
	b.Run("clear-preview", func(b *testing.B) {
		preview := []byte("thumbnail")
		file := MessageFile{MessageID: 1, Original: make([]byte, MaxFileSize), Preview: &preview}
		snapshotMessageFile(&file)
		file.Preview = nil
		b.ReportAllocs()
		for b.Loop() {
			d := MessageFiles.Changes(file)
			if !d.Changed(&MessageFiles.Preview) || d.Changed(&MessageFiles.OriginalColumn) {
				b.Fatal(d.Names())
			}
		}
	})
}

func TestFileOriginal(t *testing.T) {
	preview := []byte("small")
	f := MessageFile{MessageID: 1, Original: []byte("large"), Preview: &preview}
	snapshotMessageFile(&f)
	f.Message = &Message{ID: 1}
	f.Original[0] = 'L'
	original, ok := MessageFiles.Original(f)
	if !ok || original.Message != nil || original.revision != nil || string(original.Original) != "large" || string(*original.Preview) != "small" {
		t.Fatal(original)
	}
	original.Original[0] = 'L'
	(*original.Preview)[0] = 'S'
	d := MessageFiles.Changes(f)
	if !d.Changed(MessageFiles.OriginalColumn) || d.Changed(MessageFiles.Preview) || string(*f.Preview) != "small" {
		t.Fatal("aliased file", d.Names())
	}
}

func BenchmarkResume(b *testing.B) {
	ctx := b.Context()
	db := testdb.Postgres(b, os.DirFS("../db/migrate"))
	_, err := db.Exec(ctx, `INSERT INTO users(name,email_address,password_digest) VALUES ('Ada','ada@example.org','unused')`)
	if err != nil {
		b.Fatal(err)
	}
	token := rand.Text()
	_, err = Sessions.Create(ctx, db, Sessions.UserID.Set(1), Sessions.TokenDigest.Set(tokenDigest(token)), Sessions.UserAgent.Set("bench"), Sessions.IPAddress.Set("127.0.0.1"))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		s, err := Resume(ctx, db, token, Device{})
		if err != nil || s.User == nil || s.User.Name != "Ada" {
			b.Fatal(err)
		}
	}
}

func BenchmarkRoomInvolvement(b *testing.B) {
	ctx := b.Context()
	db := testdb.Postgres(b, os.DirFS("../db/migrate"))
	_, err := db.Exec(ctx, `INSERT INTO users(name,email_address,password_digest) VALUES ('Ada','ada@example.org','unused');
 INSERT INTO rooms(creator_id,name,kind) VALUES (1,'Tea','open');
 INSERT INTO memberships(user_id,room_id) VALUES (1,1)`)
	if err != nil {
		b.Fatal(err)
	}
	u := User{ID: 1}
	b.ReportAllocs()
	for b.Loop() {
		m, err := u.RoomInvolvement(ctx, db, 1)
		if err != nil || m.Involvement != "mentions" {
			b.Fatal(err)
		}
	}
}
