package sqlite

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/sqlite/inventory"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/signed"
	"github.com/mbriggs/grail/web/webtest"
)

func TestGalleryBucketDatabaseIdentity(t *testing.T) {
	photos, other := photoShop(t)
	g := Gallery{Photos: photos}
	galleryStorage(t, &g)
	authorize := func(*http.Request, int64) string { return "staff" }
	g.Bucket.DB = other.DB
	if _, err := g.UploadForm(make([]byte, 32), authorize); !errors.Is(err, errInvalidPhoto) {
		t.Fatalf("accepted different database handles: %v", err)
	}
	// A record.DB decorator can contain slices, making interface equality unsafe.
	type taggedDB struct {
		record.DB
		tags []string
	}
	g.DB = taggedDB{DB: photos.DB, tags: []string{"gallery"}}
	g.Bucket.DB = g.DB
	if _, err := g.UploadForm(make([]byte, 32), authorize); !errors.Is(err, errInvalidPhoto) {
		t.Fatalf("could not establish database identity: %v", err)
	}
}

// Stand in for a provider signer and enforce its contract across origins.
func galleryStorage(t *testing.T, g *Gallery) *bucket {
	t.Helper()
	b := &bucket{t: t, objects: map[string][]byte{}}
	signature := func(r *http.Request) string {
		mac := hmac.New(sha256.New, []byte("test bucket"))
		_, _ = fmt.Fprintln(mac, r.Method, r.URL.Path, r.ContentLength, r.Header.Get("Content-Type"), r.Header.Get("If-None-Match"), r.Header.Get("X-Amz-Checksum-Sha256"))
		return hex.EncodeToString(mac.Sum(nil))
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "PUT")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type,If-None-Match,X-Amz-Checksum-Sha256")
		if r.Method == "OPTIONS" {
			w.WriteHeader(204)
			return
		}
		if r.Method == "PUT" && (r.URL.Query().Get("signature") != signature(r) || r.Header.Get("Cookie") != "" || r.Header.Get("X-CSRF-Token") != "") {
			w.WriteHeader(403)
			return
		}
		b.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	links, err := signed.New[OriginalLink]("catalog.original", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	g.Bucket = &GalleryBucket{Originals: Originals{DB: g.DB, Links: links, Transport: server.Client().Transport, Bucket: server.URL}, Presign: func(r *http.Request, d time.Duration) (string, error) {
		if d != 5*time.Minute {
			return "", fmt.Errorf("unexpected upload expiry %s", d)
		}
		return r.URL.String() + "?signature=" + signature(r), nil
	}}
	return b
}

func verifyGalleryUpload(t *testing.T, c photoClient, b *bucket, grant reservation, photo []byte, unverified func()) {
	t.Helper()
	path := galleryPath + "/verify"
	verify := func(user string, status int) {
		t.Helper()
		c.request("POST", path, user, "application/x-www-form-urlencoded", []byte("token="+grant.ID), status)
	}
	verify("staff", 404)
	b.mu.Lock()
	b.loseReply = true
	b.mu.Unlock()
	if resp, err := putGallery(t, grant, photo); err == nil {
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal("expected lost reply")
	}
	unverified()
	resp, err := putGallery(t, grant, photo)
	if err != nil {
		t.Fatal(err)
	}
	if closeErr := resp.Body.Close(); closeErr != nil {
		t.Error(closeErr)
	}
	if resp.StatusCode != 412 {
		t.Fatal(resp.Status)
	}
	verify("other", 404)
	b.mu.Lock()
	b.corrupt = true
	b.mu.Unlock()
	verify("staff", 422)
	unverified()
	verify("staff", 204)
	verify("staff", 204)
}

func checkRemotePhoto(t *testing.T, g Gallery, b *bucket, row inventory.GalleryPhoto, data []byte, want int) {
	t.Helper()
	ctx := t.Context()
	if err := g.Bucket.Sweep(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	n, _ := b.count()
	if want == 200 && n != 1 || want == 404 && n != 0 {
		t.Fatal("unexpected retained objects", n)
	}
	link, err := g.Bucket.Links.SignURL(OriginalLink{row.AccessToken}, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /originals/{token}", g.Bucket)
	w := originalRequest(ctx, mux, "GET", "/originals/"+link, "")
	if w.Code != want || want == 200 && !bytes.Equal(w.Body.Bytes(), data) {
		t.Fatal(w.Code)
	}
}

func putGallery(t *testing.T, grant reservation, photo []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(t.Context(), "PUT", grant.Direct.URL, bytes.NewReader(photo))
	if err != nil {
		return nil, err
	}
	for k, v := range grant.Direct.Headers {
		req.Header.Set(k, v)
	}
	return http.DefaultClient.Do(req)
}

type beforeRead struct {
	http.RoundTripper
	edit func() error
}

func (r beforeRead) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodGet {
		if err := r.edit(); err != nil {
			return nil, err
		}
	}
	return r.RoundTripper.RoundTrip(req)
}

func TestRemoteGalleryChangeDuringVerification(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	g, other := galleryShop(t)
	b := galleryStorage(t, &g)
	// Simulate a second editor committing between HEAD and GET.
	g.Bucket.Transport = beforeRead{g.Bucket.Transport, func() error {
		_, err := other.DB.Exec(ctx, "UPDATE products SET lock_version=lock_version+1 WHERE id=1")
		return err
	}}
	h, err := g.UploadForm(make([]byte, 32), func(*http.Request, int64) string { return "staff" })
	if err != nil {
		t.Fatal(err)
	}
	c := photoClient{t: t, handler: h}
	form := c.request("GET", galleryPath, "staff", "", nil, 200)
	c.cookie = form.Result().Cookies()[0]
	c.csrf = webtest.Token(t, form)
	data := samplePNG(t, 300)
	blob, err := json.Marshal(map[string]any{"blob": photoInfo(data)})
	if err != nil {
		t.Fatal(err)
	}
	var grant reservation
	start := c.request("POST", galleryPath+"/1/uploads", "staff", "application/json", blob, 200)
	if decodeErr := json.Unmarshal(start.Body.Bytes(), &grant); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	resp, err := putGallery(t, grant, data)
	if err != nil {
		t.Fatal(err)
	}
	if closeErr := resp.Body.Close(); closeErr != nil {
		t.Error(closeErr)
	}
	if resp.StatusCode != 200 {
		t.Fatal(resp.Status)
	}
	c.request("POST", galleryPath+"/verify", "staff", "application/x-www-form-urlencoded", []byte("token="+grant.ID), 409)
	var empty bool
	if err := record.ScanRow(ctx, other.DB, "SELECT preview IS NULL FROM original_uploads", nil, &empty); err != nil || !empty {
		t.Fatal(empty, err)
	}
	if err := g.Bucket.Sweep(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n, puts := b.count(); n != 0 || puts != 1 {
		t.Fatal(n, puts)
	}
}
