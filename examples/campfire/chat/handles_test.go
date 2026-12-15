package chat

import (
	"context"
	"fmt"
	"reflect"
	"runtime"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/mbriggs/grail/arel"
	"github.com/mbriggs/grail/record"
)

// A local edit to the table value must leave the generated handle intact.
func TestTableCopy(t *testing.T) {
	var open record.Predicate[Room] = Rooms.Kind.Eq("open")
	var filter arel.Predicate[*Room] = open
	q := Rooms.Where(filter).Order(Rooms.Name.Asc(), Rooms.ID.Asc()).Limit(50)
	before, args, err := q.SQL()
	if err != nil {
		t.Fatal(err)
	}
	local := Rooms
	local.Name = arel.TextColumn[*Room]("changed")
	local.Relation = local.None()
	if local.Name == Rooms.Name || !local.Query().IsNone() {
		t.Fatal("local edits were lost")
	}
	after, params, err := Rooms.Where(Rooms.Kind.Eq("open")).Order(Rooms.Name.Asc(), Rooms.ID.Asc()).Limit(50).SQL()
	if err != nil || before != after || !reflect.DeepEqual(args, params) {
		t.Fatal(before, args, after, params, err)
	}
}

var roomQuery record.Relation[Room]

func BenchmarkRoomHandles(b *testing.B) {
	b.Run("global", func(b *testing.B) {
		for b.Loop() {
			roomQuery = Rooms.Where(Rooms.Kind.Eq("open")).Order(Rooms.Name.Asc(), Rooms.ID.Asc()).Limit(50)
		}
	})
	b.Run("localCopy", func(b *testing.B) {
		for b.Loop() {
			r := Rooms
			roomQuery = r.Where(r.Kind.Eq("open")).Order(r.Name.Asc(), r.ID.Asc()).Limit(50)
		}
	})
}

// Retaining a method value forces its receiver to escape. This measures
// callbacks saved for later, not immediate calls to job.Reference.Load.
func findMessage(ctx context.Context, db record.DB, id int64) (Message, error) {
	return Messages.Find(ctx, db, id)
}

var finder func(context.Context, record.DB, int64) (Message, error)

func BenchmarkRetainedFinder(b *testing.B) {
	b.Run("function", func(b *testing.B) {
		for b.Loop() {
			finder = findMessage
		}
	})
	b.Run("operations", func(b *testing.B) {
		for b.Loop() {
			finder = Messages.Find
		}
	})
}

// Isolate the additional memory per timeline page once rows have been
// decoded. Real searches can return vectors of very different sizes.
func BenchmarkTimelineRevisions(b *testing.B) {
	for _, n := range []int{0, 8, 64} {
		b.Run(fmt.Sprintf("%d-lexemes", n), func(b *testing.B) {
			var seed Message
			if n > 0 {
				seed.SearchDocument = &pgtype.TSVector{Valid: true, Lexemes: make([]pgtype.TSVectorLexeme, n)}
				for i := range seed.SearchDocument.Lexemes {
					seed.SearchDocument.Lexemes[i].Positions = make([]pgtype.TSVectorPosition, 1)
				}
			}
			page := make([]Message, 50)
			b.ReportAllocs()
			for b.Loop() {
				for i := range page {
					page[i] = seed
					snapshotMessage(&page[i])
				}
			}
			runtime.KeepAlive(page)
		})
	}
}

func TestMessageRevision(t *testing.T) {
	m := Message{Body: "one", SearchDocument: &pgtype.TSVector{Valid: true}}
	snapshotMessage(&m)
	if m.revision.Body != m.Body || m.revision.SearchDocument != nil || m.SearchDocument == nil {
		t.Fatal("expected only the public row to retain the generated vector")
	}
}
