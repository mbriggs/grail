package imports

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/testdata"
	"github.com/mbriggs/grail/internal/testcases"
)

func fixture(t *testing.T, source string) Plan {
	t.Helper()
	b := testdata.Export(t, source)
	p, err := Inspect(bytes.NewReader(b), int64(len(b)))
	if err != nil || p.Source != source {
		t.Fatalf("%s: %v %v", source, p, err)
	}
	return p
}

func TestExports(t *testing.T) {
	slack := fixture(t, "slack")
	if len(slack.Rooms) != 4 {
		t.Fatal(slack.Rooms)
	}
	for i, want := range []string{"channels/C01", "channels/C02", "groups/G01", "dms/D01"} {
		r := slack.Rooms[i]
		if r.Kind+"/"+r.ID != want || len(r.Files) == 0 {
			t.Fatal(r)
		}
	}
	if !slack.Rooms[0].General || !slices.Equal(slack.Rooms[0].Files, []string{"general/2024-03-01.json", "general/2024-03-02.json"}) {
		t.Fatal(slack.Rooms)
	}
	d := fixture(t, "discord")
	if len(d.Rooms) != 2 || d.Rooms[0].ID != "200" || d.Rooms[1].Parent != "200" {
		t.Fatal(d.Rooms)
	}
	for _, ref := range []string{"general.json_Files/notes-1A2B.txt", `general.json_Files\notes%2D1A2B.txt`} {
		r, err := d.openAsset("general.json", ref, 7)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		testcases.Close(t, r)
		if err != nil || string(b) != "Ship it" {
			t.Fatal(string(b), err)
		}
		if _, err = d.openAsset("general.json", ref, 6); !errors.Is(err, ErrTooLarge) {
			t.Fatal(err)
		}
	}
	if _, err := d.openAsset("dir/channel.json", "%2e%2e/general.json", maxFileSize); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}

func bundle(t *testing.T, pairs ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	if len(pairs)%2 != 0 {
		t.Fatal("missing ZIP entry body")
	}
	for len(pairs) >= 2 {
		name, body := pairs[0], pairs[1]
		pairs = pairs[2:]
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(w, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func inspect(b []byte) (Plan, error) { return Inspect(bytes.NewReader(b), int64(len(b))) }

func TestDiscovery(t *testing.T) {
	const raw = `{"guild":{"messages":[]},"channel":{"name":"messages","id":"1"},"messages":[`
	p, err := inspect([]byte(raw + strings.Repeat(" ", headSize) + "]}"))
	if err != nil || p.Rooms[0].Name != "messages" {
		t.Fatal(p, err)
	}
	const thread = `{"channel":{"id":"2","type":"GuildPrivateThread","categoryId":"1"},"messages":[]}`
	p, err = inspect(bundle(t, "__MACOSX/ignored.json", thread, ".DS_Store", "junk", "export/.hidden/a.json", thread, "export/a.json", thread, "export/z.JSON", raw+"]}"))
	if err != nil || len(p.Rooms) != 2 || p.Rooms[0].Files[0] != "z.JSON" || p.Rooms[1].Parent != "" {
		t.Fatal(p, err)
	}
	p, err = inspect(bundle(t, "channels.json", "[]", "users.json", "[]", "discord.json", thread))
	if err != nil || p.Source != "slack" {
		t.Fatal(p, err)
	}
}

type damagedEntry struct{ io.Reader }

func (damagedEntry) Close() error { return io.ErrUnexpectedEOF }

func TestArchiveBounds(t *testing.T) {
	const raw = `{"channel":{"id":"1"},"messages":[]}`
	const duplicate = `{"channel":{"id":"1","id":"2"},"messages":[]}`
	if _, err := inspect([]byte(duplicate)); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("ambiguous channel accepted: %v", err)
	}
	damaged := bundle(t, "one.json", raw)
	damaged[bytes.Index(damaged, []byte(raw))+1] ^= 1
	for _, b := range [][]byte{damaged, []byte("PK\x03\x04bad"), []byte("{}"), []byte(strings.Repeat(" ", headSize) + raw), bundle(t, "users.json", "[]", "channels.json", "{"), bundle(t, "one.json", raw, "one.json", raw)} {
		if _, err := inspect(b); !errors.Is(err, ErrUnreadable) {
			t.Fatalf("accepted bad export: %v", err)
		}
	}
	src := strings.NewReader(strings.Repeat("x", 100))
	e := entry{size: 1, open: func() (io.ReadCloser, error) { return io.NopCloser(src), nil }}
	for _, limit := range []int64{-1, maxFileSize + 1} {
		if _, err := e.read(limit, false); !errors.Is(err, ErrTooLarge) || src.Len() != 100 {
			t.Fatalf("invalid read limit %d: %v, %d remaining", limit, err, src.Len())
		}
	}
	if _, err := e.read(8, false); !errors.Is(err, ErrTooLarge) || src.Len() != 91 {
		t.Fatalf("understated size: %v, %d remaining", err, src.Len())
	}
	e.size = maxFileSize + 1
	if _, err := e.read(maxFileSize, false); !errors.Is(err, ErrTooLarge) || src.Len() != 91 {
		t.Fatal("oversized entry opened")
	}
	e = entry{size: 1, open: func() (io.ReadCloser, error) {
		return damagedEntry{strings.NewReader("x")}, nil
	}}
	if data, err := e.read(1, false); !errors.Is(err, ErrUnreadable) || data != nil {
		t.Fatalf("failed close returned %q, %v", data, err)
	}
}

// Refused later, it left the rooms before it imported and the rest unreachable.
func TestOversizedChannelRefusedAtOnce(t *testing.T) {
	small := `{"channel":{"id":"1"},"messages":[]}`
	large := `{"channel":{"id":"2"},"messages":[` + strings.Repeat(" ", maxFileSize) + `]}`
	for name, files := range map[string][]string{
		"discord": {"a.json", small, "b.json", large},
		"slack":   {"users.json", "[]", "channels.json", `[{"id":"C1","name":"general"}]`, "general/2024-03-01.json", "[" + strings.Repeat(" ", maxFileSize) + "]"},
	} {
		if _, err := inspect(bundle(t, files...)); !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := inspect(bundle(t, "a.json", small, "photo.json", strings.Repeat(" ", maxFileSize+1))); err != nil {
		t.Error("refused for a file that isn't a channel:", err)
	}
}
