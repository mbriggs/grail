package storage_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mbriggs/grail/storage"
)

const bucketKey = "photo-ABCDEFGHIJKLMNOPQRSTUVWXYZ"

func testBucket(t *testing.T, handler http.HandlerFunc) storage.Bucket {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	return storage.Bucket{URL: s.URL + "/bucket/", Prefix: "images/", KeyPrefix: "photo-", Limit: 32, Transport: s.Client().Transport}
}

func TestBucketStore(t *testing.T) {
	var mu sync.Mutex
	var data []byte
	b := testBucket(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/bucket/images/"+bucketKey {
			t.Errorf("object path %q", r.URL)
			w.WriteHeader(400)
			return
		}
		switch r.Method {
		case http.MethodPut:
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("missing create-only condition")
			}
			if data != nil {
				w.WriteHeader(412)
				return
			}
			body, err := io.ReadAll(r.Body)
			sum := sha256.Sum256(body)
			if err != nil || r.Header.Get("X-Amz-Checksum-Sha256") != base64.StdEncoding.EncodeToString(sum[:]) {
				t.Error("missing checksum", err)
			}
			data = body
		case http.MethodDelete:
			if data == nil {
				w.WriteHeader(404)
				return
			}
			data = nil
			w.WriteHeader(204)
		case http.MethodHead, http.MethodGet:
			if data == nil {
				w.WriteHeader(404)
				return
			}
			w.Header().Set("ETag", `"v1"`)
			http.ServeContent(w, r, "image", time.Time{}, bytes.NewReader(data))
		default:
			t.Error(r.Method)
		}
	})
	checkStore(t, b, bucketKey)
}

func TestBucketUpload(t *testing.T) {
	ctx := t.Context()
	data := []byte("image")
	u := storage.DirectUpload{Size: int64(len(data)), Media: "image/png", Digest: sha256.Sum256(data)}
	checksum := base64.StdEncoding.EncodeToString(u.Digest[:])
	b := testBucket(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		if r.Method == http.MethodHead {
			if r.Header.Get("X-Amz-Checksum-Mode") != "ENABLED" {
				t.Error("no checksum request")
			}
			w.Header().Set("X-Amz-Checksum-Sha256", checksum)
		} else if r.Header.Get("If-Match") != `"v1"` {
			t.Error("GET without version check")
		}
		http.ServeContent(w, r, "image", time.Time{}, bytes.NewReader(data))
	})
	req, options, err := b.UploadRequest(ctx, bucketKey, u)
	if err != nil {
		t.Fatal(err)
	}
	if req.Method != "PUT" || req.ContentLength != u.Size || req.Header.Get("Content-Type") != u.Media || !options.Verify ||
		options.Headers["If-None-Match"] != "*" || options.Headers["X-Amz-Checksum-Sha256"] != checksum {
		t.Fatal(req, options)
	}
	for k, v := range options.Headers {
		if req.Header.Get(k) != v {
			t.Error(k, v, req.Header)
		}
	}
	if verifyErr := b.Verify(ctx, bucketKey, u.Size, u.Digest); verifyErr != nil {
		t.Fatal(verifyErr)
	}
	if verifyErr := b.Verify(ctx, bucketKey, u.Size+1, u.Digest); !errors.Is(verifyErr, storage.ErrInvalidUpload) {
		t.Fatal(verifyErr)
	}
	if got, readErr := b.ReadUpload(ctx, bucketKey, u); readErr != nil || !bytes.Equal(got, data) {
		t.Fatal(got, readErr)
	}
	u.Digest[0] ^= 1
	if got, readErr := b.ReadUpload(ctx, bucketKey, u); !errors.Is(readErr, storage.ErrInvalidUpload) || got != nil {
		t.Fatal(got, readErr)
	}
	u.Size = b.Limit + 1
	if _, _, signErr := b.UploadRequest(ctx, bucketKey, u); !errors.Is(signErr, storage.ErrInvalidUpload) {
		t.Fatal(signErr)
	}
}

func TestBucketListing(t *testing.T) {
	ctx := t.Context()
	for _, mode := range []string{"complete", "repeat", "missing", "malformed", "failure", "oversize"} {
		t.Run(mode, func(t *testing.T) {
			b := testBucket(t, func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.URL.Path != "/bucket" || q.Get("prefix") != "images/" || q.Get("list-type") != "2" {
					t.Error(r.URL)
				}
				token := q.Get("continuation-token")
				if token == "" {
					writeBucket(t, w, `<ListBucketResult><Contents><Key>images/%s</Key></Contents><IsTruncated>true</IsTruncated><NextContinuationToken>a+/=</NextContinuationToken></ListBucketResult>`, bucketKey)
					return
				}
				if token != "a+/=" {
					t.Error(token)
				}
				switch mode {
				case "complete":
					writeBucket(t, w, `<ListBucketResult><Contents><Key>images/%sA</Key></Contents><Contents><Key>images/other</Key></Contents><Contents><Key>elsewhere/%s</Key></Contents></ListBucketResult>`, bucketKey, bucketKey)
				case "repeat":
					writeBucket(t, w, "<ListBucketResult><IsTruncated>true</IsTruncated><NextContinuationToken>a+/=</NextContinuationToken></ListBucketResult>")
				case "missing":
					writeBucket(t, w, "<ListBucketResult><IsTruncated>true</IsTruncated></ListBucketResult>")
				case "malformed":
					writeBucket(t, w, "<ListBucketResult>")
				case "failure":
					w.WriteHeader(500)
				case "oversize":
					writeBucket(t, w, "<ListBucketResult/>%s", strings.Repeat(" ", 8<<20))
				}
			})
			keys, err := b.Keys(ctx)
			if mode == "complete" {
				if err != nil || len(keys) != 2 || !keys[bucketKey] || !keys[bucketKey+"A"] {
					t.Error(keys, err)
				}
			} else if err == nil || keys != nil {
				t.Error("partial inventory", keys, err)
			}
		})
	}
}

func TestBucketDownload(t *testing.T) {
	for _, mode := range []string{"range", "head", "lost", "truncated", "changed", "duplicate", "redirect", "encoded", "digest"} {
		t.Run(mode, func(t *testing.T) {
			upload := storage.DirectUpload{Size: 5, Digest: sha256.Sum256([]byte("other"))}
			b := testBucket(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("ETag", `"one"`)
				if r.Method == http.MethodHead {
					w.Header().Set("Content-Length", "5")
					w.Header().Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(upload.Digest[:]))
					return
				}
				if r.Header.Get("If-Match") != `"one"` || r.Header.Get("Accept-Encoding") != "identity" {
					t.Error(r.Header)
				}
				switch mode {
				case "head":
					t.Error("unexpected GET")
				case "lost":
					w.WriteHeader(412)
					return
				case "truncated":
					w.Header().Set("Content-Length", "5")
					writeBucket(t, w, "abc")
					return
				case "changed":
					w.Header().Set("ETag", `"two"`)
				case "duplicate":
					w.Header().Add("ETag", `"one"`)
				case "redirect":
					http.Redirect(w, r, "/private", http.StatusFound)
					return
				case "encoded":
					w.Header().Set("Content-Encoding", "gzip")
				case "range":
					if r.Header.Get("Range") != "bytes=2-4" {
						t.Error(r.Header)
					}
				}
				http.ServeContent(w, r, "source", time.Time{}, strings.NewReader("abcde"))
			})
			if mode == "digest" {
				got, err := b.ReadUpload(t.Context(), bucketKey, upload)
				if !errors.Is(err, storage.ErrInvalidUpload) || got != nil {
					t.Fatal(got, err)
				}
				return
			}
			r := httptest.NewRequestWithContext(t.Context(), "GET", "/download", nil)
			if mode == "head" {
				r.Method = "HEAD"
			}
			if mode == "range" {
				r.Header.Set("Range", "bytes=-3")
			}
			w := httptest.NewRecorder()
			err := b.ServeDownload(w, r, bucketKey, "file.txt")
			switch mode {
			case "range":
				if err != nil || w.Code != 206 || w.Body.String() != "cde" || w.Header().Get("Content-Range") != "bytes 2-4/5" {
					t.Fatal(err, w)
				}
			case "head":
				if err != nil || w.Code != 200 || w.Header().Get("Content-Length") != "5" || w.Body.Len() != 0 {
					t.Fatal(err, w)
				}
			default:
				if err == nil || w.Body.Len() != 0 || len(w.Header()) != 0 {
					t.Fatal("partial response", err, w)
				}
			}
		})
	}
}

func TestBucketValidation(t *testing.T) {
	t.Run("headers", testBucketHeaders)
	t.Run("transport", testBucketTransport)
	b := testBucket(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected request", r.URL) })
	for _, base := range []string{"/bucket", "http://host?q=1", "http://x@y", "mailto:me", "https://host/#path"} {
		invalid := b
		invalid.URL = base
		if _, err := invalid.Stat(t.Context(), bucketKey); !errors.Is(err, fs.ErrInvalid) {
			t.Error(base, err)
		}
	}
	for _, prefix := range []string{"..", "../", "/", "images", "images?query/", "one/../two/"} {
		invalid := b
		invalid.Prefix = prefix
		if err := invalid.Remove(t.Context(), bucketKey); !errors.Is(err, fs.ErrInvalid) {
			t.Error(prefix, err)
		}
	}
}

func testBucketHeaders(t *testing.T) {
	digest := sha256.Sum256([]byte("x"))
	sum := base64.StdEncoding.EncodeToString(digest[:])
	for _, mode := range []string{"missing", "empty", "weak", "quoted", "duplicate", "checksum", "encoded", "failure"} {
		t.Run(mode, func(t *testing.T) {
			b := testBucket(t, func(w http.ResponseWriter, _ *http.Request) {
				h := w.Header()
				h.Set("Content-Length", "1")
				h.Set("ETag", `"one"`)
				h.Set("X-Amz-Checksum-Sha256", sum)
				switch mode {
				case "missing":
					h.Del("ETag")
				case "empty":
					h.Set("ETag", `""`)
				case "weak":
					h.Set("ETag", `W/"one"`)
				case "quoted":
					h.Set("ETag", `"one"two"`)
				case "duplicate":
					h.Add("ETag", `"one"`)
				case "checksum":
					h.Add("X-Amz-Checksum-Sha256", sum)
				case "encoded":
					h.Set("Content-Encoding", "gzip")
				case "failure":
					w.WriteHeader(http.StatusServiceUnavailable)
				}
			})
			err := b.Verify(t.Context(), bucketKey, 1, digest)
			if err == nil {
				t.Fatal("accepted invalid HEAD response")
			}
			if mode == "checksum" && (!errors.Is(err, storage.ErrInvalidUpload) || !strings.Contains(err.Error(), "stored size or checksum does not match")) {
				t.Fatal(err)
			}
		})
	}
}

type brokenReply struct {
	io.Reader
	err    error
	closes int
}

func (r *brokenReply) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		if err := req.Body.Close(); err != nil {
			return nil, err
		}
	}
	if r.err != nil {
		return nil, r.err
	}
	return &http.Response{StatusCode: http.StatusOK, Body: r}, nil
}

func (r *brokenReply) Close() error {
	r.closes++
	return io.ErrClosedPipe
}

func testBucketTransport(t *testing.T) {
	ctx := t.Context()
	reply := &brokenReply{Reader: http.NoBody, err: io.ErrUnexpectedEOF}
	b := storage.Bucket{URL: "https://example.test", KeyPrefix: "photo-", Limit: 1, Transport: reply}
	if _, err := b.Stat(ctx, bucketKey); !errors.Is(err, reply.err) {
		t.Fatal(err)
	}
	reply.err = nil
	if _, err := b.Stat(ctx, bucketKey); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
	if created, err := b.Put(ctx, bucketKey, []byte("x")); created || !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(created, err)
	}
	if err := b.Remove(ctx, bucketKey); !errors.Is(err, io.ErrClosedPipe) || reply.closes != 3 {
		t.Fatal(reply.closes, err)
	}
}

func writeBucket(t *testing.T, w http.ResponseWriter, format string, args ...any) {
	t.Helper()
	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		t.Error(err)
	}
}
