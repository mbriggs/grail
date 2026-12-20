package cable

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/internal/testdb"
	"github.com/mbriggs/grail/migrate"
	_ "modernc.org/sqlite"
)

func encryption(t testing.TB, keys ...[]byte) Encryption {
	t.Helper()
	e, err := NewEncryption(keys...)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

type mismatchedBatch struct {
	messageLog
	size int
}

func (b mismatchedBatch) readMany(context.Context, []cursor, int) ([]readResult, error) {
	return make([]readResult, b.size), nil
}

func TestEncryptedLog(t *testing.T) {
	config := encryption(t, bytes.Repeat([]byte{1}, 32))
	for _, size := range []int{0, 2} {
		log := EncryptedLog{store: mismatchedBatch{size: size}, encryption: config}
		rows, err := log.readMany(t.Context(), []cursor{{topic: "one"}}, 1)
		if rows != nil || err == nil {
			t.Fatalf("accepted %d results for one cursor", size)
		}
	}
	runCase := testcases.Expect(t, 2)
	runCase("postgres", func(t *testing.T) {
		db := testdb.Postgres(t, Migrations())
		exerciseEncryption(t, Postgres{DB: db})
	})
	runCase("sqlite", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "encrypted.db")
		r := migrate.Runner{SQLitePath: path, Sources: []fs.FS{SQLiteMigrations()}}
		if err := r.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer testcases.Close(t, db)
		exerciseEncryption(t, SQLite{DB: db})
	})
}

func exerciseEncryption[S interface {
	messageLog
	Encrypted(Encryption) EncryptedLog
}](t *testing.T, db S) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	old, next := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	original := encryption(t, old)
	t.Run("idle", func(t *testing.T) {
		disabled := original
		disabled.MaxBytes = 0
		for _, config := range []Encryption{{}, disabled} {
			log := db.Encrypted(config)
			if _, err := log.Head(ctx, "idle"); !errors.Is(err, ErrEncryption) {
				t.Errorf("head: %v", err)
			}
			if _, err := log.Read(ctx, "idle", 0, 1); !errors.Is(err, ErrEncryption) {
				t.Errorf("read: %v", err)
			}
			if _, err := log.readMany(ctx, []cursor{{topic: "idle"}}, 1); !errors.Is(err, ErrEncryption) {
				t.Errorf("poll: %v", err)
			}
			if err := log.BroadcastBatch(ctx, nil); !errors.Is(err, ErrEncryption) {
				t.Errorf("batch: %v", err)
			}
		}
	})
	t.Run("writer", func(t *testing.T) {
		writeCtx, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()
		config := original
		config.MaxBytes = 2
		if err := config.validateSize(-1); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("negative size returned %v", err)
		}
		log := db.Encrypted(config)
		w, err := NewWriter(log, WriterOptions{BatchSize: 3, Delay: time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		for _, payload := range []string{"ab", "abc", "cd"} {
			var want error
			if payload == "abc" {
				want = ErrTooLarge
			}
			if enqueueErr := w.Enqueue("writer", []byte(payload)); !errors.Is(enqueueErr, want) {
				t.Errorf("enqueue %q: got %v, want %v", payload, enqueueErr, want)
			}
		}
		if closeErr := w.Close(writeCtx); closeErr != nil {
			t.Error(closeErr)
		}
		rows, err := log.Read(writeCtx, "writer", 0, 3)
		if err != nil || len(rows) != 2 || string(rows[0].Payload) != "ab" || string(rows[1].Payload) != "cd" {
			t.Fatal(rows, err)
		}
	})
	before := db.Encrypted(encryption(t, next, old))
	after := db.Encrypted(encryption(t, old, next))
	retired := db.Encrypted(encryption(t, next))
	secret := []byte("private hello")
	large := bytes.Repeat(secret, 1000)
	batch := []Broadcast{{"room", secret}, {"other", nil}, {"room", secret}, {"room", large}}
	if err := before.BroadcastBatch(ctx, batch); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(batch[0].Payload, []byte("private hello")) {
		t.Fatal("mutated caller batch")
	}
	raw, err := db.Read(ctx, "room", 0, 3)
	if err != nil || len(raw) != 3 || bytes.Equal(raw[0].Payload, raw[1].Payload) || bytes.Contains(raw[0].Payload, secret) || len(raw[2].Payload) >= len(large) {
		t.Fatal("unexpected stored bytes", err)
	}
	if n, broadcastErr := after.Broadcast(ctx, "room", []byte{0, 255}); broadcastErr != nil || n != 4 {
		t.Fatal(n, broadcastErr)
	}
	if rows, readErr := db.Encrypted(original).Read(ctx, "room", 0, 4); !errors.Is(readErr, ErrDecryption) || rows != nil {
		t.Fatal("partial read", readErr)
	}
	if _, readErr := retired.Read(ctx, "room", 0, 1); !errors.Is(readErr, ErrDecryption) {
		t.Fatal("retired key", readErr)
	}
	for _, reader := range []EncryptedLog{before, after} {
		rows, readErr := reader.Read(ctx, "room", 0, 4)
		if readErr != nil || len(rows) != 4 || !bytes.Equal(rows[0].Payload, secret) || !bytes.Equal(rows[2].Payload, large) || !bytes.Equal(rows[3].Payload, []byte{0, 255}) {
			t.Fatal("rotation", readErr)
		}
	}
	if _, broadcastErr := db.Broadcast(ctx, "copy", raw[0].Payload); broadcastErr != nil {
		t.Fatal(broadcastErr)
	}
	l := (Stream{Source: after}).Shared()
	if l.db == nil {
		t.Fatal("lost shared batch reads")
	}
	results, err := l.db.readMany(ctx, []cursor{{"copy", 0}, {"room", 3}, {"other", 0}, {"room", 7}}, 4)
	if err != nil || len(results) != 4 {
		t.Fatal(len(results), err)
	}
	if !errors.Is(results[0].err, ErrDecryption) || results[0].messages != nil || !errors.Is(results[3].err, ErrGap) {
		t.Fatal("cursor errors", results[0].err, results[3].err)
	}
	for i, want := range [][]byte{{0, 255}, nil} {
		r := results[i+1]
		if r.err != nil || len(r.messages) != 1 || !bytes.Equal(r.messages[0].Payload, want) {
			t.Fatal(i, r.err, r.messages)
		}
	}
	sub, err := l.Resume("room", 3)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if m, nextErr := sub.Next(ctx); nextErr != nil || m.Position != 4 || !bytes.Equal(m.Payload, []byte{0, 255}) {
		t.Fatal(m, nextErr)
	}
	limited := original
	limited.MaxBytes = len(large) - 1
	if _, readErr := db.Encrypted(limited).Read(ctx, "room", 2, 1); !errors.Is(readErr, ErrTooLarge) {
		t.Fatal("decompression", readErr)
	}
	if broadcastBatchErr := db.Encrypted(limited).BroadcastBatch(ctx, []Broadcast{{"rollback", secret}, {"rollback", large}}); !errors.Is(broadcastBatchErr, ErrTooLarge) {
		t.Fatal(broadcastBatchErr)
	}
	if pos, headErr := after.Head(ctx, "rollback"); headErr != nil || pos != 0 {
		t.Fatal(pos, headErr)
	}
	writer, err := NewWriter(after, WriterOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err = writer.Enqueue("async", secret); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if rows, err := retired.Read(ctx, "async", 0, 1); err != nil || len(rows) != 1 || !bytes.Equal(rows[0].Payload, secret) {
		t.Fatal(rows, err)
	}
	legacy := append([]byte(signature), secret...)
	if _, err := db.Broadcast(ctx, "legacy", legacy); err != nil {
		t.Fatal(err)
	}
	migration := original.WithPlaintextThrough("legacy", 1)
	mixed := db.Encrypted(migration)
	if _, err := mixed.Broadcast(ctx, "legacy", large); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Broadcast(ctx, "legacy", secret); err != nil {
		t.Fatal(err)
	}
	if rows, err := mixed.Read(ctx, "legacy", 0, 2); err != nil || len(rows) != 2 || !bytes.Equal(rows[0].Payload, legacy) || !bytes.Equal(rows[1].Payload, large) {
		t.Fatal("legacy mixed", err)
	}
	for _, strict := range []Encryption{original, migration.WithPlaintextThrough("legacy", 0)} {
		if _, err := db.Encrypted(strict).Read(ctx, "legacy", 0, 1); !errors.Is(err, ErrDecryption) {
			t.Fatal("legacy leak", err)
		}
	}
	if rows, err := mixed.Read(ctx, "legacy", 0, 3); !errors.Is(err, ErrDecryption) || rows != nil {
		t.Fatal("plaintext past cutoff", err)
	}
	if n, err := mixed.Trim(ctx, time.Now().Add(time.Hour), 100); err != nil || n == 0 {
		t.Fatal(n, err)
	}
	if _, err := mixed.Read(ctx, "legacy", 0, 3); !errors.Is(err, ErrGap) {
		t.Fatal(err)
	}
}

func TestEncryptionFrame(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	for _, keys := range [][][]byte{nil, {key[:31]}, {key, key}} {
		if _, err := NewEncryption(keys...); !errors.Is(err, ErrEncryption) {
			t.Fatal(err)
		}
	}
	if _, err := (Encryption{}).seal("room", nil); !errors.Is(err, ErrEncryption) {
		t.Fatal(err)
	}
	e := encryption(t, key)
	// Ruby OpenSSL AES-256-GCM with IV 1..12 and the Grail header plus topic.
	frame, err := hex.DecodeString("474c0100630dcd2966c4336691125448bbb25b4f0102030405060708090a0b0c759833a38de095c3342ab592880334009de4f35e4dae83")
	if err != nil {
		t.Fatal(err)
	}
	mixed, sealErr := e.WithLegacyWrites().seal("room:7", []byte("overlap"))
	if sealErr != nil || !bytes.HasPrefix(mixed, frame[:headerSize]) {
		t.Fatalf("legacy header mismatch: %v", sealErr)
	}
	if data, openErr := e.open("room:7", Message{1, mixed}); openErr != nil || string(data) != "overlap" {
		t.Fatal(data, openErr)
	}
	if data, opErr := e.open("room:7", Message{1, frame}); opErr != nil || string(data) != "private" {
		t.Fatal(data, opErr)
	}
	for i := range frame {
		changed := bytes.Clone(frame)
		changed[i] ^= 1
		for _, bad := range [][]byte{changed, frame[:i]} {
			if _, opErr := e.open("room:7", Message{1, bad}); !errors.Is(opErr, ErrDecryption) {
				t.Fatal(i, opErr)
			}
		}
	}
	e.Compress = false
	data := bytes.Repeat([]byte("x"), 2048)
	plain, err := e.seal("x", data)
	if err != nil || len(plain) < len(data) {
		t.Fatal(len(plain), err)
	}
	e.Compress = true
	e.MaxBytes = len(data)
	if got, err := e.open("x", Message{1, plain}); err != nil || !bytes.Equal(got, data) {
		t.Fatal(err)
	}
}

func FuzzEncryptedMessage(f *testing.F) {
	e := encryption(f, make([]byte, 32))
	e.MaxBytes = 4096
	for _, data := range [][]byte{nil, {0, 255}, bytes.Repeat([]byte("x"), 4096)} {
		raw, err := e.seal("topic", data)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		m := Message{1, data}
		if got, err := e.open("topic", m); err == nil {
			if len(got) > e.MaxBytes {
				t.Fatal("oversize")
			}
			if _, err := e.open("other", m); !errors.Is(err, ErrDecryption) {
				t.Fatal("topic substitution")
			}
		}
	})
}
