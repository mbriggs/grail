package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/record/sqlite"
)

const sessionID = "part+a/=b"

// The Ruby SDK can send parts in parallel. Assemble only the tags named
// in the completion request, in manifest order.
type archiveBucket struct {
	parts                             map[int][]byte
	cancel                            context.CancelFunc
	fault                             string
	object                            []byte
	starts, aborts, completions, puts int
	mu                                sync.Mutex
}

func (b *archiveBucket) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	q := r.URL.Query()
	w.Header().Set("Content-Type", "application/xml")
	switch {
	case r.Method == "GET":
		if b.object == nil {
			w.WriteHeader(404)
			return
		}
		testcases.WriteString(t, w, string(b.object))
	case r.Method == "POST" && q.Has("uploads"):
		b.starts++
		b.parts = make(map[int][]byte)
		testcases.WriteString(t, w, fmt.Sprintf("<InitiateMultipartUploadResult><UploadId>%s</UploadId></InitiateMultipartUploadResult>", sessionID))
	case r.Method == "PUT" && !q.Has("uploadId"):
		b.puts++
		if b.object != nil {
			w.WriteHeader(412)
			return
		}
		b.object = data
	case q.Get("uploadId") != sessionID:
		w.WriteHeader(400)
	case r.Method == "DELETE":
		b.aborts++
		if b.fault == "abort" {
			w.WriteHeader(503)
			return
		}
		if b.parts == nil {
			w.WriteHeader(404)
			return
		}
		b.parts = nil
		w.WriteHeader(204)
	case r.Method == "PUT":
		n, _ := strconv.Atoi(q.Get("partNumber"))
		if n == 2 {
			switch b.fault {
			case "fail-part", "abort":
				w.WriteHeader(400)
				testcases.WriteString(t, w, "<Error><Code>InvalidPart</Code></Error>")
				return
			case "interrupted":
				panic(http.ErrAbortHandler)
			case "cancel":
				b.cancel()
				<-r.Context().Done()
				return
			}
		}
		sum := sha256.Sum256(data)
		if strings.Contains(r.URL.Path, "/snapshots/") && r.Header.Get("X-Amz-Checksum-Sha256") != base64.StdEncoding.EncodeToString(sum[:]) {
			w.WriteHeader(400)
			return
		}
		b.parts[n] = data
		w.Header().Set("ETag", fmt.Sprintf(`"p%d"`, n))
	case r.Method == "POST":
		b.finish(t, w, r, data)
	default:
		w.WriteHeader(400)
	}
}

func (b *archiveBucket) finish(t *testing.T, w http.ResponseWriter, r *http.Request, data []byte) {
	b.completions++
	var doc struct {
		Parts []struct {
			ETag, ChecksumSHA256 string
			PartNumber           int
		} `xml:"Part"`
	}
	if xml.Unmarshal(data, &doc) != nil || len(doc.Parts) != len(b.parts) {
		w.WriteHeader(400)
		return
	}
	if b.fault == "fail-complete" {
		w.WriteHeader(400)
		testcases.WriteString(t, w, "<Error><Code>InvalidPart</Code></Error>")
		return
	}
	if b.fault == "embedded" {
		testcases.WriteString(t, w, "  <Error><Code>InternalError</Code></Error>")
		return
	}
	if b.object != nil && r.Header.Get("If-None-Match") == "*" {
		w.WriteHeader(412)
		return
	}
	var joined bytes.Buffer
	for i, p := range doc.Parts {
		part := b.parts[p.PartNumber]
		sum := sha256.Sum256(part)
		if p.PartNumber != i+1 || p.ETag != fmt.Sprintf(`"p%d"`, i+1) || len(part) == 0 || i+1 < len(doc.Parts) && len(part) != 5<<20 || strings.Contains(r.URL.Path, "/snapshots/") && p.ChecksumSHA256 != base64.StdEncoding.EncodeToString(sum[:]) {
			w.WriteHeader(400)
			return
		}
		joined.Write(part)
	}
	b.object = joined.Bytes()
	b.parts = nil
	if b.fault == "lost" {
		panic(http.ErrAbortHandler)
	}
	testcases.WriteString(t, w, `<CompleteMultipartUploadResult><ETag>"done"</ETag></CompleteMultipartUploadResult>`)
}

func archiveServer(t *testing.T, b *archiveBucket) Archives {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { b.serve(t, w, r) }))
	t.Cleanup(srv.Close)
	return Archives{Transport: srv.Client().Transport, Bucket: srv.URL + "/shop"}
}

func archiveFile(t *testing.T, data []byte) *os.File {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "stock.sqlite")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenInRoot(dir, filepath.Base(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testcases.Close(t, f) })
	return f
}

type closeFault struct {
	http.RoundTripper
	method string
	query  string
}
type archiveResponse struct{ io.ReadCloser }

func (r archiveResponse) Close() error {
	return errors.Join(r.ReadCloser.Close(), io.ErrUnexpectedEOF)
}

func (f closeFault) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := f.RoundTripper.RoundTrip(r)
	if err == nil && r.Method == f.method && strings.Contains(r.URL.RawQuery, f.query) {
		res.Body = archiveResponse{res.Body}
	}
	return res, err
}

func TestArchiveCloseFailures(t *testing.T) {
	ctx := t.Context()
	data := bytes.Repeat([]byte("a"), archivePart)
	src := archiveFile(t, data)
	for _, tc := range []struct{ method, query string }{{"POST", "uploads"}, {"PUT", "partNumber="}} {
		b := new(archiveBucket)
		store := archiveServer(t, b)
		store.Transport = closeFault{store.Transport, tc.method, tc.query}
		_, err := store.Save(ctx, src)
		b.mu.Lock()
		if !errors.Is(err, io.ErrUnexpectedEOF) || b.aborts != 1 || b.parts != nil || b.object != nil {
			t.Errorf("%s %s left a multipart upload after close failure: %v, aborts %d", tc.method, tc.query, err, b.aborts)
		}
		b.mu.Unlock()
	}

	// A completed object can still be verified by a fresh read.
	store := archiveServer(t, new(archiveBucket))
	tr := store.Transport
	store.Transport = closeFault{tr, "POST", "uploadId="}
	digest, err := store.Save(ctx, src)
	if err != nil || digest != sha256.Sum256(data) {
		t.Fatal("completed object", err)
	}
	store.Transport = closeFault{tr, "GET", ""}
	dir := t.TempDir()
	if err = store.Restore(ctx, digest, filepath.Join(dir, "copy.db")); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal("incomplete restore", err)
	}
	if entries, readErr := os.ReadDir(dir); readErr != nil || len(entries) != 0 {
		t.Fatal("unpublished files", entries, readErr)
	}
}

func TestArchiveRecovery(t *testing.T) {
	data := bytes.Repeat([]byte("inventory"), 700000)
	src := archiveFile(t, data)
	for _, fault := range []string{"fail-part", "interrupted", "cancel", "abort", "fail-complete", "embedded", "lost"} {
		t.Run(fault, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			b := &archiveBucket{fault: fault, cancel: cancel}
			a := archiveServer(t, b)
			digest, err := a.Save(ctx, src)
			b.mu.Lock()
			defer b.mu.Unlock()
			if digest != sha256.Sum256(data) || b.aborts != 1 || b.starts != 1 {
				t.Fatal(digest, b.starts, b.aborts, err)
			}
			if fault == "lost" {
				if err != nil || !bytes.Equal(b.object, data) {
					t.Fatal(err)
				}
				return
			}
			if err == nil || b.object != nil {
				t.Fatal("accepted failed upload", err)
			}
			if fault == "abort" {
				if b.parts == nil || !strings.Contains(err.Error(), "abort snapshot upload") || !strings.Contains(err.Error(), "HTTP 400") {
					t.Fatal(err)
				}
			} else if b.parts != nil {
				t.Fatal("leaked upload")
			}
			if fault == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		})
	}
}

func TestArchiveSnapshot(t *testing.T) {
	ctx := t.Context()
	a, _ := photoShop(t)
	if _, err := a.DB.Exec(ctx, "CREATE TABLE documents(body BLOB);INSERT INTO documents VALUES(randomblob(6000000))"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "export.db")
	if err := sqlite.Backup(ctx, a.DB, path); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenInRoot(dir, filepath.Base(path))
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, f)
	b := &archiveBucket{}
	archives := archiveServer(t, b)
	sum, err := archives.Save(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if again, saveErr := archives.Save(ctx, f); saveErr != nil || again != sum {
		t.Fatal(again, saveErr)
	}
	out := filepath.Join(t.TempDir(), "printer.db")
	if restoreErr := archives.Restore(ctx, sum, out); restoreErr != nil {
		t.Fatal(restoreErr)
	}
	if restoreErr := archives.Restore(ctx, sum, out); !errors.Is(restoreErr, os.ErrExist) {
		t.Fatal(restoreErr)
	}
	db, err := sqlite.Open(ctx, out)
	if err != nil {
		t.Fatal(err)
	}
	defer testcases.Close(t, db)
	var n int
	if err := record.ScanRow(t.Context(), db, "SELECT length(body) FROM documents", nil, &n); err != nil || n != 6000000 {
		t.Fatal(n, err)
	}
	b.mu.Lock()
	b.object[0] ^= 1
	b.mu.Unlock()
	if _, err := archives.Save(ctx, f); err == nil {
		t.Fatal("trusted conflicting bytes")
	}
	if err := archives.Restore(ctx, sum, out+".bad"); err == nil {
		t.Fatal("published corrupt snapshot")
	}
	if _, err := os.Stat(out + ".bad"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestRailsArchive(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	dir := t.TempDir()
	buckets := map[string]*archiveBucket{}
	inputs := map[string][]byte{}
	keys := []string{"small", "threshold", "large", "fail-part", "fail-complete"}
	for _, key := range keys {
		size := 8 << 20
		if key == "small" {
			size = 3 << 20
		}
		if key == "threshold" {
			size = 5 << 20
		}
		data := bytes.Repeat([]byte("abcd1234"), size/8)
		data[len(data)-1] = '!'
		inputs[key] = data
		if err := os.WriteFile(filepath.Join(dir, key), data, 0600); err != nil {
			t.Fatal(err)
		}
		buckets[key] = &archiveBucket{fault: key}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := buckets[strings.TrimPrefix(r.URL.Path, "/shop/")]
		if b == nil {
			w.WriteHeader(404)
			return
		}
		b.serve(t, w, r)
	}))
	defer server.Close()
	script, err := filepath.Abs("testdata/archive.rb")
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-I" + root + "/activesupport/lib", "-I" + root + "/actionpack/lib", "-I" + root + "/activestorage/lib", script, server.URL}
	cmd := testcases.Ruby(t.Context(), append(args, keys...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	for _, key := range keys {
		t.Run(key, func(t *testing.T) {
			ref := buckets[key]
			ref.mu.Lock()
			defer ref.mu.Unlock()
			got := &archiveBucket{fault: key}
			_, err := archiveServer(t, got).Save(t.Context(), archiveFile(t, inputs[key]))
			got.mu.Lock()
			defer got.mu.Unlock()
			if (err != nil) != strings.HasPrefix(key, "fail") || !bytes.Equal(got.object, ref.object) || got.aborts != ref.aborts || got.starts != ref.starts || got.completions != ref.completions || got.puts != ref.puts {
				t.Fatalf("Rails %d/%d/%d/%d, Go %d/%d/%d/%d: %v", ref.starts, ref.completions, ref.aborts, ref.puts, got.starts, got.completions, got.aborts, got.puts, err)
			}
			if err == nil && !bytes.Equal(inputs[key], got.object) {
				t.Fatal("object differs")
			}
		})
	}
}

func TestArchiveSmall(t *testing.T) {
	src := archiveFile(t, []byte("printer"))
	b := &archiveBucket{}
	shop := archiveServer(t, b)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := shop.Save(ctx, src); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for range 2 {
		if sum, err := shop.Save(t.Context(), src); err != nil || sum != sha256.Sum256([]byte("printer")) {
			t.Fatal(sum, err)
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.puts != 2 || b.starts != 0 || string(b.object) != "printer" {
		t.Fatal(b.puts, b.starts)
	}
}
