package chat

import (
	"os"
	"reflect"
	"testing"

	"grail/internal/testdb"
	"grail/record"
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
				if f.revision == nil || f.revision.Original[0] != 'a' || !MessageFiles.Changes(f).Changed(MessageFiles.Original) {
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
