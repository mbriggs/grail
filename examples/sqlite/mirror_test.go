package sqlite

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/internal/testcases"
	"github.com/mbriggs/grail/record"
)

func TestPhotoMirrorRecovery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a, b := photoShop(t)
	photo := a.upload(t, 32)
	first := a.attach(t, 1, photo)
	second := a.attach(t, 2, photo)
	want := samplePNG(t, 32)
	sum := sha256.Sum256(want)
	key := "inventory/" + photo.key
	var mu sync.Mutex
	var stored []byte
	puts, deletes := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == "GET" && r.URL.Path == "/bucket":
			q := r.URL.Query()
			if q.Get("prefix") != "inventory/" || q.Get("list-type") != "2" {
				t.Error(q)
			}
			testcases.WriteString(t, w, "<ListBucketResult>")
			switch q.Get("continuation-token") {
			case "":
				testcases.WriteString(t, w, fmt.Sprintf("<Contents><Key>other/%s</Key></Contents><Contents><Key>inventory/notes</Key></Contents><IsTruncated>true</IsTruncated><NextContinuationToken>a+/=</NextContinuationToken>", photo.key))
			case "a+/=":
				if stored != nil {
					testcases.WriteString(t, w, fmt.Sprintf("<Contents><Key>%s</Key></Contents>", key))
				}
			default:
				t.Error(q)
			}
			testcases.WriteString(t, w, "</ListBucketResult>")
		case r.Method == "PUT" && r.URL.Path == "/bucket/"+key:
			puts++
			if puts == 1 {
				w.WriteHeader(503)
				return
			}
			data, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Equal(data, want) || r.Header.Get("X-Amz-Checksum-Sha256") != base64.StdEncoding.EncodeToString(sum[:]) || r.Header.Get("If-None-Match") != "*" {
				t.Error("invalid upload", err)
			}
			stored = data
			panic(http.ErrAbortHandler) // durable write, lost acknowledgement
		case r.Method == "DELETE" && r.URL.Path == "/bucket/"+key:
			deletes++
			if deletes == 1 {
				w.WriteHeader(503)
				return
			}
			stored = nil
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	run := func(fail bool, uploads, removals int, exists bool) {
		t.Helper()
		err := a.Mirror(ctx, server.Client().Transport, server.URL+"/bucket")
		mu.Lock()
		defer mu.Unlock()
		if (err != nil) != fail || puts != uploads || deletes != removals || (stored != nil) != exists {
			t.Fatalf("err=%v PUTs=%d DELETEs=%d bytes=%d", err, puts, deletes, len(stored))
		}
	}
	run(true, 1, 0, false)
	run(true, 2, 0, true)
	run(false, 2, 0, true)
	check := func(link string, status int) {
		t.Helper()
		mux := http.NewServeMux()
		mux.Handle("GET /photos/{token}", a)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", link, nil))
		if w.Code != status {
			t.Fatal(w.Code)
		}
	}
	detach := func(id int64) {
		t.Helper()
		if _, err := inventory.ProductPhotos.Destroy(ctx, b.DB, id); err != nil {
			t.Fatal(err)
		}
		if err := b.Sweep(ctx, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	detach(1)
	check(first, 404)
	check(second, 200)
	run(false, 2, 0, true)
	detach(2)
	run(true, 2, 1, true)
	check(second, 404)
	run(false, 2, 2, false)
	run(false, 2, 2, false)
}

func TestPhotoMirrorLateWrite(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprintf("lost-reply=%t", late), func(t *testing.T) {
			a, b := photoShop(t)
			photo := a.upload(t, 16)
			a.attach(t, 1, photo)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			started, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var mu sync.Mutex
			stored := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "PUT" {
					if _, err := io.Copy(io.Discard, r.Body); err != nil {
						t.Error(err)
					}
					close(started)
					<-release
					mu.Lock()
					stored = true
					mu.Unlock()
					close(finished)
					return
				}
				mu.Lock()
				defer mu.Unlock()
				switch r.Method {
				case "GET":
					testcases.WriteString(t, w, "<ListBucketResult>")
					if stored {
						testcases.WriteString(t, w, fmt.Sprintf("<Contents><Key>inventory/%s</Key></Contents>", photo.key))
					}
					testcases.WriteString(t, w, "</ListBucketResult>")
				case "DELETE":
					stored = false
				default:
					t.Error(r.Method)
				}
			}))
			defer server.Close()
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			upload, stop := context.WithCancel(ctx)
			defer stop()
			result := make(chan error, 1)
			go func() { result <- a.Mirror(upload, server.Client().Transport, server.URL) }()
			select {
			case <-started:
			case err := <-result:
				t.Fatal("missing upload", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if _, err := inventory.ProductPhotos.Destroy(ctx, b.DB, 1); err != nil {
				t.Fatal(err)
			}
			if err := b.Sweep(ctx, time.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if late {
				stop()
			} else {
				unblock()
			}
			if err := <-result; (err != nil) != late {
				t.Fatal(err)
			}
			unblock()
			<-finished
			if late {
				if err := b.Mirror(ctx, server.Client().Transport, server.URL); err != nil {
					t.Fatal(err)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if stored {
				t.Fatal("remote original survived cleanup")
			}
		})
	}
}

func TestRailsPhotoMirror(t *testing.T) {
	root := testcases.Reference(t, "GRAIL_RAILS_ROOT")
	cmd := testcases.Ruby(t.Context(), "-I"+root+"/activesupport/lib", "-I"+root+"/actionpack/lib", "-I"+root+"/activestorage/lib", "testdata/mirror.rb")
	cmd.Stdin = bytes.NewReader(samplePNG(t, 16))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// Two shops can observe a missing key in the same poll. Only one PUT
// may create the object. A truncated listing cannot authorize a delete.
func TestPhotoMirrorInventory(t *testing.T) {
	a, b := photoShop(t)
	photo := a.upload(t, 32)
	a.attach(t, 1, photo)
	want := samplePNG(t, 32)
	sum := sha256.Sum256(want)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var mu sync.Mutex
	puts, lists, checks := 0, 0, 0
	both := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			mu.Lock()
			lists++
			n := lists
			mu.Unlock()
			if n <= 2 {
				testcases.WriteString(t, w, "<ListBucketResult/>")
				return
			}
			testcases.WriteString(t, w, "<ListBucketResult><IsTruncated>true</IsTruncated><NextContinuationToken>same</NextContinuationToken><Contents><Key>inventory/photo-ABCDEFGHIJKLMNOPQRSTUVWXYZ</Key></Contents></ListBucketResult>")
		case "PUT":
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("missing create condition")
			}
			mu.Lock()
			puts++
			n := puts
			mu.Unlock()
			if n == 1 {
				select {
				case <-both:
				case <-ctx.Done():
					t.Error(ctx.Err())
				}
			} else if n == 2 {
				close(both)
				w.WriteHeader(http.StatusPreconditionFailed)
			} else {
				t.Error("extra PUT")
			}
		case "HEAD":
			if r.URL.Path != "/inventory/"+photo.key || r.Header.Get("X-Amz-Checksum-Mode") != "ENABLED" {
				t.Error("wrong object verification", r.URL, r.Header)
			}
			mu.Lock()
			checks++
			mu.Unlock()
			w.Header().Set("Content-Length", fmt.Sprint(len(want)))
			w.Header().Set("ETag", `"first"`)
			w.Header().Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(sum[:]))
		default:
			t.Error(r.Method)
		}
	}))
	defer server.Close()
	done := make(chan error, 2)
	for _, p := range []Photos{a, b} {
		go func() { done <- p.Mirror(ctx, server.Client().Transport, server.URL) }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if err := a.Mirror(ctx, server.Client().Transport, server.URL); err == nil || ctx.Err() != nil {
		t.Fatal("repeated continuation", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if puts != 2 || lists != 4 || checks != 1 {
		t.Fatalf("PUTs=%d lists=%d checks=%d", puts, lists, checks)
	}
}

// Gallery originals were left out of the copy, and one that lives only in the bucket was
// deleted from it as if it had been swept.
func TestPhotoMirrorGallery(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a, _ := photoShop(t)
	local := a.upload(t, 32)
	remote, reserved, swept := photoPrefix+rand.Text(), photoPrefix+rand.Text(), photoPrefix+rand.Text()
	f := inventory.GalleryPhotos
	for token, set := range map[string][]record.Assignment[inventory.GalleryPhoto]{
		"local":  {f.BlobKey.Set(local.key), f.Preview.Null()},
		"remote": {f.BlobKey.Set(remote), f.Preview.Set([]byte("png"))},
	} {
		if _, err := f.Create(ctx, a.DB, append(set, f.AccessToken.Set(token), f.ProductID.Set(1), f.Filename.Set("tea.png"))...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := inventory.OriginalUploads.Create(ctx, a.DB, inventory.OriginalUploads.BlobKey.Set(reserved)); err != nil {
		t.Fatal(err)
	}
	b := &bucket{t: t, objects: map[string][]byte{}}
	for _, key := range []string{remote, reserved, swept} {
		b.objects["inventory/"+key] = []byte("original")
	}
	server := httptest.NewServer(b)
	defer server.Close()
	if err := a.Mirror(ctx, server.Client().Transport, server.URL); err != nil {
		t.Fatal(err)
	}
	got := slices.Sorted(maps.Keys(b.objects))
	want := []string{"inventory/" + local.key, "inventory/" + remote, "inventory/" + reserved}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the bucket has %v, want %v", got, want)
	}
}
