package sqlite

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record/sqlite"
	"github.com/mbriggs/grail/signed"
)

type bucket struct {
	t                  *testing.T
	objects            map[string][]byte
	puts               int
	mu                 sync.Mutex
	loseReply, corrupt bool
}

func (b *bucket) count() (int, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.objects), b.puts
}

func (b *bucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := strings.TrimPrefix(r.URL.Path, "/")
	if key == "" && r.Method == "GET" {
		testcases.WriteString(b.t, w, "<ListBucketResult>")
		for name := range b.objects {
			testcases.WriteString(b.t, w, fmt.Sprintf("<Contents><Key>%s</Key></Contents>", name))
		}
		testcases.WriteString(b.t, w, "</ListBucketResult>")
		return
	}
	data, ok := b.objects[key]
	switch r.Method {
	case "PUT":
		b.puts++
		if r.Header.Get("If-None-Match") != "*" {
			w.WriteHeader(400)
			return
		}
		if ok {
			w.WriteHeader(412)
			return
		}
		body, err := io.ReadAll(r.Body)
		sum := sha256.Sum256(body)
		if err != nil || r.Header.Get("X-Amz-Checksum-Sha256") != base64.StdEncoding.EncodeToString(sum[:]) {
			w.WriteHeader(400)
			return
		}
		b.objects[key] = body
		if b.loseReply {
			b.loseReply = false
			panic(http.ErrAbortHandler)
		}
	case "DELETE":
		delete(b.objects, key)
		w.WriteHeader(204)
	case "GET", "HEAD":
		if !ok {
			w.WriteHeader(404)
			return
		}
		if r.Header.Get("X-Amz-Checksum-Mode") == "ENABLED" {
			sum := sha256.Sum256(data)
			if b.corrupt {
				sum[0] ^= 1
				b.corrupt = false
			}
			w.Header().Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(sum[:]))
		}
		w.Header().Set("ETag", `"object"`)
		http.ServeContent(w, r, key, time.Time{}, bytes.NewReader(data))
	default:
		w.WriteHeader(405)
	}
}

func remoteShop(t *testing.T, handler http.Handler) (Originals, Originals) {
	a, b := photoShop(t)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	links, err := signed.New[OriginalLink]("catalog.original", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	one := Originals{DB: a.DB, Links: links, Transport: server.Client().Transport, Bucket: server.URL}
	two := one
	two.DB = b.DB
	return one, two
}

func TestOriginalPublication(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store := &bucket{t: t, objects: map[string][]byte{}, loseReply: true, corrupt: true}
	a, b := remoteShop(t, store)
	data := samplePNG(t, 32)
	upload, err := a.Reserve(ctx, sha256.Sum256(data))
	if err != nil {
		t.Fatal(err)
	}
	if _, publishErr := upload.Publish(ctx, bytes.NewReader(samplePNG(t, 33))); !errors.Is(publishErr, errInvalidPhoto) {
		t.Fatal(publishErr)
	}
	if _, puts := store.count(); puts != 0 {
		t.Fatal("sent invalid bytes")
	}
	publish := func() (Published, error) { return upload.Publish(ctx, bytes.NewReader(data)) }
	if p, publishErr := publish(); publishErr == nil || p.key != "" {
		t.Fatal("lost reply", p, publishErr)
	}
	if p, publishErr := publish(); !errors.Is(publishErr, errInvalidPhoto) || p.key != "" {
		t.Fatal("wrong checksum", p, publishErr)
	}
	if sweepErr := b.Sweep(ctx, time.Now().Add(-time.Hour)); sweepErr != nil {
		t.Fatal(sweepErr)
	}
	photo, err := publish()
	if err != nil {
		t.Fatal(err)
	}
	if n, puts := store.count(); n != 1 || puts != 3 {
		t.Fatal(n, puts)
	}
	var staged bool
	_, err = sqlite.Transaction(ctx, a.DB, func(tx *sqlite.Tx) (inventory.ProductPhoto, error) {
		if _, execErr := tx.ExecContext(ctx, "PRAGMA defer_foreign_keys=ON"); execErr != nil {
			return inventory.ProductPhoto{}, execErr
		}
		row, attachErr := photo.Attach(ctx, tx, 999, "tea.png", "Tea")
		staged = attachErr == nil
		return row, attachErr
	})
	if !staged || err == nil {
		t.Fatal("expected deferred commit failure", staged, err)
	}
	if found, existsErr := inventory.ProductPhotos.Exists(ctx, sqlite.Wrap(b.DB)); existsErr != nil || found {
		t.Fatal(found, existsErr)
	}
	attach := func(id int64) (inventory.ProductPhoto, error) {
		return sqlite.Transaction(ctx, b.DB, func(tx *sqlite.Tx) (inventory.ProductPhoto, error) {
			return photo.Attach(ctx, tx, id, "tea.png", "Tea")
		})
	}
	row, err := attach(1)
	if err != nil || row.BlobKey != upload.key || row.Caption != "Tea" {
		t.Fatal(row, err)
	}
	if _, attachErr := attach(2); attachErr == nil {
		t.Fatal("reservation reused")
	}
	if sweepErr := a.Sweep(ctx, time.Now().Add(time.Hour)); sweepErr != nil {
		t.Fatal(sweepErr)
	}
	token, err := a.Links.SignURL(OriginalLink{row.AccessToken}, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /originals/{token}", a)
	w := originalRequest(ctx, mux, "GET", "/originals/"+token, "")
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) {
		t.Fatal(w.Code, w.Body)
	}
	if _, err := inventory.ProductPhotos.Destroy(ctx, sqlite.Wrap(b.DB), 1); err != nil {
		t.Fatal(err)
	}
	if err := a.Sweep(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n, _ := store.count(); n != 0 {
		t.Fatal(n)
	}
}

func TestAbandonedOriginal(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store := &bucket{t: t, objects: map[string][]byte{}}
	started, resume := make(chan struct{}), make(chan struct{})
	a, b := remoteShop(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" {
			close(started)
			<-resume
		}
		store.ServeHTTP(w, r)
	}))
	data := samplePNG(t, 16)
	upload, err := a.Reserve(ctx, sha256.Sum256(data))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan Published, 1)
	go func() {
		p, publishErr := upload.Publish(ctx, bytes.NewReader(data))
		if publishErr != nil {
			t.Error(publishErr)
		}
		done <- p
	}()
	select {
	case <-started:
	case <-done:
		t.Fatal("no PUT")
	case <-time.After(10 * time.Second):
		close(resume)
		t.Fatal("stalled")
	}
	err = b.Sweep(ctx, time.Now().Add(time.Hour))
	close(resume)
	p := <-done
	if err != nil || p.key == "" {
		t.Fatal(err, p)
	}
	if n, _ := store.count(); n != 1 {
		t.Fatal(n)
	}
	if _, err := sqlite.Transaction(ctx, a.DB, func(tx *sqlite.Tx) (inventory.ProductPhoto, error) {
		return p.Attach(ctx, tx, 1, "", "")
	}); err == nil {
		t.Fatal("attached expired upload")
	}
	if err := b.Sweep(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n, _ := store.count(); n != 0 {
		t.Fatal(n)
	}
}

func TestRailsOriginalIntegrity(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	const ruby = `
require "active_support"
require "active_support/rails"
require "active_support/core_ext"
require "active_storage/service"
require "active_storage/errors"
require "active_storage/service/disk_service"
require "tmpdir"
require "openssl"
require "stringio"
Dir.mktmpdir do |root|
  disk = ActiveStorage::Service::DiskService.new(root: root)
  data = STDIN.binmode.read
  checksum = OpenSSL::Digest::MD5.base64digest(data)
  begin
    disk.upload("original", StringIO.new(data + "x"), checksum: checksum)
    abort "accepted corrupt upload"
  rescue ActiveStorage::IntegrityError
    abort "left corrupt upload" if disk.exist?("original")
  end
  disk.upload("original", StringIO.new(data), checksum: checksum)
  STDOUT.binmode.write(disk.download("original"))
end`
	data := samplePNG(t, 32)
	cmd := testcases.Ruby(t.Context(), "-I"+root+"/activesupport/lib", "-I"+root+"/actionpack/lib", "-I"+root+"/activestorage/lib", "-e", ruby)
	cmd.Stdin = bytes.NewReader(data)
	want, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(want))
	}
	store := &bucket{t: t, objects: map[string][]byte{}}
	shop, _ := remoteShop(t, store)
	upload, err := shop.Reserve(t.Context(), sha256.Sum256(data))
	if err != nil {
		t.Fatal(err)
	}
	if _, publishErr := upload.Publish(t.Context(), bytes.NewReader(append(data, 'x'))); !errors.Is(publishErr, errInvalidPhoto) {
		t.Fatal(publishErr)
	}
	if n, _ := store.count(); n != 0 {
		t.Fatal(n)
	}
	p, err := upload.Publish(t.Context(), bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if !bytes.Equal(store.objects["inventory/"+p.key], want) {
		t.Fatal("retry bytes differ")
	}
}
