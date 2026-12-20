package sqlite

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"image"
	"image/png"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/testdb"
	driver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func photoShop(t testing.TB) (Photos, Photos) {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testcases.Close(t, root) })
	links, err := signed.New[string]("catalog.photo", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	db := shopDatabase(t)
	peer, err := sqlite.Open(t.Context(), testdb.SQLitePath(t, db))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testcases.Close(t, peer) })
	a := Photos{DB: db, Files: root, Links: links}
	b := Photos{DB: peer, Files: root, Links: links}
	for _, name := range []string{"Tea", "Tea refill"} {
		if _, err := (inventory.ProductInput{Name: name}).Create(t.Context(), a.DB); err != nil {
			t.Fatal(err)
		}
	}
	return a, b
}

func samplePNG(t testing.TB, width int) []byte {
	var src bytes.Buffer
	if err := png.Encode(&src, image.NewRGBA(image.Rect(0, 0, width, 8))); err != nil {
		t.Fatal(err)
	}
	return src.Bytes()
}

func (p Photos) upload(t testing.TB, width int) Photo {
	t.Helper()
	data := samplePNG(t, width)
	photo, err := p.Upload(t.Context(), bytes.NewReader(data), sha256.Sum256(data))
	if err != nil {
		t.Fatal(err)
	}
	return photo
}

func (p Photos) attach(t testing.TB, id int64, photo Photo) string {
	t.Helper()
	row, err := sqlite.Transaction(t.Context(), p.DB, func(tx *sqlite.Tx) (inventory.ProductPhoto, error) {
		return p.Attach(t.Context(), tx, id, photo)
	})
	if err != nil {
		t.Fatal(err)
	}
	link, err := p.Links.SignURL(row.AccessToken, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	return "/photos/" + link
}

func TestRailsPhotoOrientation(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	a, b := photoShop(t)
	rails, openErr := os.OpenRoot(root)
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer testcases.Close(t, rails)
	raw, err := rails.ReadFile("activestorage/test/fixtures/files/racecar_mirrored_rotated.jpg")
	if err != nil {
		t.Fatal(err)
	}
	photo, err := a.Upload(t.Context(), bytes.NewReader(raw), sha256.Sum256(raw))
	if err != nil {
		t.Fatal(err)
	}
	url := a.attach(t, 1, photo)
	legacy := []string{"256.png", "256-v2.png"}
	for _, name := range legacy {
		if writeFileErr := a.Files.WriteFile(photo.key+"/"+name, samplePNG(t, 256), 0600); writeFileErr != nil {
			t.Fatal(writeFileErr)
		}
	}
	mux := http.NewServeMux()
	mux.Handle("GET /photos/{token}", b)
	for range 2 {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", url, nil))
		cfg, decodeConfigErr := png.DecodeConfig(w.Body)
		if decodeConfigErr != nil || w.Code != 200 || cfg.Width != 171 || cfg.Height != 256 {
			t.Fatalf("thumbnail %d: %v %v", w.Code, cfg, decodeConfigErr)
		}
	}
	if sweepErr := b.Sweep(t.Context(), time.Now().Add(time.Hour)); sweepErr != nil {
		t.Fatal(sweepErr)
	}
	for _, name := range legacy {
		if _, statErr := a.Files.Stat(photo.key + "/" + name); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatal("legacy preview remains", name, statErr)
		}
	}
	if _, statErr := a.Files.Stat(photo.key + "/" + photoThumbnail); statErr != nil {
		t.Fatal(statErr)
	}
	original, err := b.Files.ReadFile(photo.key + "/original")
	if err != nil || !bytes.Equal(original, raw) {
		t.Fatal("changed original", err)
	}
}

func TestSharedProductPhoto(t *testing.T) {
	t.Parallel()
	a, b := photoShop(t)
	mux := http.NewServeMux()
	mux.Handle("GET /photos/{token}", b)
	get := func(path string, width int) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", path, nil))
		if w.Header().Get("Cache-Control") != "private, no-store" {
			t.Error("cacheable response")
		}
		if width == 0 {
			if w.Code != 404 {
				t.Errorf("revoked link returned %d", w.Code)
			}
			return
		}
		img, err := png.Decode(w.Body)
		if err != nil || w.Code != 200 || img.Bounds().Dx() != width {
			t.Errorf("photo response %d, want PNG width %d, err %v", w.Code, width, err)
		}
	}
	ctx := t.Context()
	shared := a.upload(t, 512)
	tea := a.attach(t, 1, shared)
	refill := a.attach(t, 2, shared)
	get(tea+"x", 0)
	start := make(chan struct{})
	var readers sync.WaitGroup
	for i := range 8 {
		readers.Go(func() { <-start; get([]string{tea, refill}[i%2], 256) })
	}
	close(start)
	readers.Wait()
	prefix := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), "GET", tea, nil)
	req.Header.Set("Range", "bytes=0-7")
	mux.ServeHTTP(prefix, req)
	if prefix.Code != 206 || prefix.Body.String() != "\x89PNG\r\n\x1a\n" || prefix.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("thumbnail range", prefix.Code, prefix.Header())
	}
	files, err := fs.ReadDir(a.Files.FS(), shared.key)
	if err != nil || len(files) != 2 || files[0].Name() != photoThumbnail || files[1].Name() != "original" {
		t.Fatal(files, err)
	}
	sweep := func() {
		t.Helper()
		if err := b.Sweep(ctx, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	other := a.upload(t, 32)
	replacement := a.attach(t, 1, other)
	sweep()
	get(tea, 0)
	get(refill, 256)
	get(replacement, 32)
	renewed := a.attach(t, 1, shared)
	get(tea, 0)
	get(renewed, 256)
	get(replacement, 0)
	if _, err := inventory.ProductPhotos.Destroy(ctx, a.DB, 2); err != nil {
		t.Fatal(err)
	}
	sweep()
	get(refill, 0)
	get(renewed, 256)
	if _, err := inventory.Products.Destroy(ctx, a.DB, 1, 0); err != nil {
		t.Fatal(err)
	}
	sweep()
	get(renewed, 0)
	if entries, err := fs.ReadDir(a.Files.FS(), "."); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}

// An exit after Link leaves both names for the same bytes. An interrupted
// duplicate PUT can also leave a separate partial file in a live directory.
func TestPhotoStagingRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a, b := photoShop(t)
	photo := a.upload(t, 512)
	a.attach(t, 1, photo)
	a.attach(t, 2, photo)
	thumb, err := a.thumbnail(t.Context(), photo.key)
	if err != nil {
		t.Fatal(err)
	}
	dir := photo.key + "/"
	before := time.Now().Add(-time.Hour)
	old := before.Add(-time.Hour)
	for _, name := range []string{"original", photoThumbnail, ""} {
		tmp := dir + rand.Text()
		if name == "" {
			err = a.Files.WriteFile(tmp, []byte("partial"), 0600)
		} else {
			err = a.Files.Link(dir+name, tmp)
		}
		if err != nil {
			t.Fatal(err)
		}
		if chtimesErr := a.Files.Chtimes(tmp, old, old); chtimesErr != nil {
			t.Fatal(chtimesErr)
		}
	}
	if _, destroyErr := inventory.ProductPhotos.Destroy(ctx, a.DB, 1); destroyErr != nil {
		t.Fatal(destroyErr)
	}

	// Pause an identical retry after its first write. Simulate a sweep
	// that observed the old directory timestamp before the retry began.
	data := samplePNG(t, 512)
	reader, writer := io.Pipe()
	defer testcases.Close(t, writer)
	done := make(chan error, 1)
	go func() {
		defer testcases.Close(t, reader)
		done <- a.publish(t.Context(), reader, photoUpload{photo.key, storage.DirectUpload{Digest: sha256.Sum256(data)}})
	}()
	if _, writeErr := writer.Write(data); writeErr != nil {
		t.Fatal(writeErr)
	}
	if chtimesErr := a.Files.Chtimes(photo.key, old, old); chtimesErr != nil {
		t.Fatal(chtimesErr)
	}
	if sweepErr := b.Sweep(ctx, before); sweepErr != nil {
		t.Fatal(sweepErr)
	}
	testcases.Close(t, writer)
	if doneErr := <-done; doneErr != nil {
		t.Fatal(doneErr)
	}
	files, err := fs.ReadDir(b.Files.FS(), photo.key)
	if err != nil || len(files) != 2 || files[0].Name() != photoThumbnail || files[1].Name() != "original" {
		t.Fatal(files, err)
	}
	if got, err := b.thumbnail(t.Context(), photo.key); err != nil || !bytes.Equal(got, thumb) {
		t.Fatal("thumbnail lost", err)
	}
	if _, err := inventory.ProductPhotos.Destroy(ctx, b.DB, 2); err != nil {
		t.Fatal(err)
	}
	if err := a.Sweep(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Files.Stat(photo.key); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("unclaimed directory survived", err)
	}
}

func TestPhotoCleanup(t *testing.T) {
	t.Parallel()
	a, b := photoShop(t)
	ctx := t.Context()
	data := samplePNG(t, 64)
	if _, err := a.Upload(t.Context(), bytes.NewReader(data), [32]byte{}); err == nil {
		t.Fatal("accepted checksum mismatch")
	}
	truncated := io.MultiReader(bytes.NewReader(data[:16]), iotest.ErrReader(io.ErrUnexpectedEOF))
	if _, err := a.Upload(t.Context(), truncated, sha256.Sum256(data)); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	if _, err := a.Upload(t.Context(), bytes.NewReader(data[:16]), sha256.Sum256(data[:16])); err == nil {
		t.Fatal("published corrupt image with a valid checksum")
	}
	entries, err := fs.ReadDir(a.Files.FS(), ".")
	if err != nil || len(entries) != 3 {
		t.Fatal(entries, err)
	}
	for _, entry := range entries {
		if _, statErr := a.Files.Stat(entry.Name() + "/original"); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatal("published failed upload", statErr)
		}
	}
	abandoned := a.upload(t, 32)
	rolledBack := b.upload(t, 16)
	abort := errors.New("abort product edit")
	_, err = sqlite.Transaction(ctx, a.DB, func(tx *sqlite.Tx) (inventory.ProductPhoto, error) {
		row, attachErr := a.Attach(ctx, tx, 1, rolledBack)
		if attachErr != nil {
			return row, attachErr
		}
		if n, countErr := inventory.ProductPhotos.Count(ctx, b.DB); countErr != nil || n != 0 {
			t.Fatalf("dirty read %d %v", n, countErr)
		}
		return row, abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	if sweepErr := b.Sweep(ctx, time.Now().Add(-time.Hour)); sweepErr != nil {
		t.Fatal(sweepErr)
	}
	if entries, readDirErr := fs.ReadDir(a.Files.FS(), "."); readDirErr != nil || len(entries) != 5 {
		t.Fatal(entries, readDirErr)
	}
	if sweepErr := a.Sweep(ctx, time.Now().Add(time.Hour)); sweepErr != nil {
		t.Fatal(sweepErr)
	}
	if entries, readDirErr := fs.ReadDir(a.Files.FS(), "."); readDirErr != nil || len(entries) != 0 {
		t.Fatal(entries, readDirErr)
	}
	_, err = sqlite.Transaction(ctx, b.DB, func(tx *sqlite.Tx) (inventory.ProductPhoto, error) { return b.Attach(ctx, tx, 1, abandoned) })
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("attached after purge", err)
	}
}

func TestPhotoPurgeDuringAttach(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a, b := photoShop(t)
	if _, err := b.DB.ExecContext(ctx, "PRAGMA busy_timeout=0"); err != nil {
		t.Fatal(err)
	}
	photo := a.upload(t, 32)
	sweep := func() error { return b.Sweep(ctx, time.Now().Add(time.Hour)) }
	_, err := sqlite.Transaction(ctx, a.DB, func(tx *sqlite.Tx) (inventory.ProductPhoto, error) {
		row, err := a.Attach(ctx, tx, 1, photo)
		if err != nil {
			return row, err
		}
		// The second connection sees no committed reference yet. Its
		// sweep must take the writer lock before deciding to unlink.
		failure := sweep()
		busy, ok := errors.AsType[*driver.Error](failure)
		if !ok || busy.Code() != sqlite3.SQLITE_BUSY {
			t.Fatalf("sweep during attach: %v", failure)
		}
		return row, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sweep(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.thumbnail(t.Context(), photo.key); err != nil {
		t.Fatal("lost committed photo", err)
	}
}

func BenchmarkProductPhoto(b *testing.B) {
	a, reader := photoShop(b)
	mux := http.NewServeMux()
	mux.Handle("GET /photos/{token}", reader)
	photo := a.upload(b, 512)
	url := a.attach(b, 1, photo)
	request := httptest.NewRequestWithContext(b.Context(), "GET", url, nil)
	serve := func(b *testing.B) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, request)
		if w.Code != http.StatusOK {
			b.Fatal(w.Code)
		}
	}
	serve(b)
	b.Run("Cached", func(b *testing.B) {
		for b.Loop() {
			serve(b)
		}
	})
	b.Run("Generate", func(b *testing.B) {
		for b.Loop() {
			if err := a.Files.Remove(photo.key + "/" + photoThumbnail); err != nil {
				b.Fatal(err)
			}
			serve(b)
		}
	})
}

// Hold two uploads inside the image decoder. A third
// request must wait before reading the staged file back into memory.
func TestPhotoDecodeBudget(t *testing.T) {
	a, b := photoShop(t)
	client := newPhotoClient(t, b)
	data := samplePNG(t, 64)
	ticket := client.reserve(photoInfo(data), 200)
	cached := a.upload(t, 64)
	if _, err := a.thumbnail(t.Context(), cached.key); err != nil {
		t.Fatal(err)
	}
	original, err := a.reserve()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Files.WriteFile(original.key+"/original", data, 0600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		entered := make(chan struct{}, 3)
		release := make(chan struct{})
		var decodes sync.WaitGroup
		defer decodes.Wait()
		defer close(release)
		a.decode = func(data []byte) (*storage.Image, error) {
			entered <- struct{}{}
			<-release
			return storage.DecodeImage(data)
		}
		b.decode = a.decode
		for range 2 {
			decodes.Go(func() {
				if _, err := a.Upload(t.Context(), bytes.NewReader(data), sha256.Sum256(data)); err != nil {
					t.Error(err)
				}
			})
		}
		synctest.Wait()
		if len(entered) != 2 {
			t.Fatalf("expected two active decodes, got %d", len(entered))
		}
		decodes.Go(func() {
			if _, err := b.thumbnail(t.Context(), original.key); err != nil {
				t.Error(err)
			}
		})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, "PUT", ticket.Direct.URL, bytes.NewReader(data))
		req.Header.Set("Content-Type", "image/png")
		done := make(chan struct{})
		go func() {
			defer close(done)
			client.handler.ServeHTTP(httptest.NewRecorder(), req)
		}()
		synctest.Wait()
		if len(entered) != 2 {
			t.Errorf("%d simultaneous image decodes", len(entered))
		}
		select {
		case <-done:
			t.Error("direct PUT bypassed busy decoders")
		default:
		}
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Error("canceled PUT still waiting")
		}
		if _, err := b.thumbnail(t.Context(), cached.key); err != nil {
			t.Fatal(err)
		}
	})
	client.save("staff", "1", ticket.ID, 422)
	client.request("PUT", ticket.Direct.URL, "", "image/png", data, 204)
	client.save("staff", "1", ticket.ID, 303)
}

func TestPhotoPurgeDuringDetach(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a, b := photoShop(t)
	if _, err := b.DB.ExecContext(ctx, "PRAGMA busy_timeout=0"); err != nil {
		t.Fatal(err)
	}
	photo := a.upload(t, 32)
	a.attach(t, 1, photo)
	a.attach(t, 2, photo)
	abort := errors.New("undo detach")
	for _, step := range []struct {
		id             int64
		rollback, keep bool
	}{{1, false, true}, {2, true, true}, {2, false, false}} {
		_, err := sqlite.Transaction(ctx, a.DB, func(tx *sqlite.Tx) (int, error) {
			if _, err := inventory.ProductPhotos.Destroy(ctx, tx, step.id); err != nil {
				return 0, err
			}
			// The original may be the last reference in this transaction.
			// The other connection cannot purge until the outcome is known.
			err := b.Sweep(ctx, time.Now().Add(time.Hour))
			if busy, ok := errors.AsType[*driver.Error](err); !ok || busy.Code() != sqlite3.SQLITE_BUSY {
				t.Fatalf("during detach: %v", err)
			}
			if step.rollback {
				return 0, abort
			}
			return 0, nil
		})
		if step.rollback && !errtree.Exact(err, abort) || !step.rollback && err != nil {
			t.Fatal(step, err)
		}
		if sweepErr := b.Sweep(ctx, time.Now().Add(time.Hour)); sweepErr != nil {
			t.Fatal(sweepErr)
		}
		_, err = a.Files.Stat(photo.key + "/original")
		if step.keep && err != nil || !step.keep && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(step, err)
		}
	}
}
