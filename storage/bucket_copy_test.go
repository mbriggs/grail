package storage_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mbriggs/grail/storage"
)

func TestBucketCopy(t *testing.T) {
	ctx := t.Context()
	disk, key := newDisk(t)
	if created, err := disk.Put(ctx, key, []byte("blue")); err != nil || !created {
		t.Fatal(created, err)
	}
	// Equal lengths and the same opaque ETag cannot establish equality.
	for _, tc := range []struct {
		want     error
		existing string
	}{{nil, "blue"}, {storage.ErrInvalidUpload, "gold"}} {
		t.Run(tc.existing, func(t *testing.T) {
			var checks atomic.Int32
			b := testBucket(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/bucket/images/"+key {
					t.Error(r.URL)
				}
				switch r.Method {
				case http.MethodPut:
					body, err := io.ReadAll(r.Body)
					if err != nil || string(body) != "blue" || r.Header.Get("If-None-Match") != "*" {
						t.Error(string(body), err, r.Header)
					}
					w.WriteHeader(http.StatusPreconditionFailed)
				case http.MethodHead:
					checks.Add(1)
					sum := sha256.Sum256([]byte(tc.existing))
					w.Header().Set("Content-Length", "4")
					w.Header().Set("ETag", `"v1"`)
					w.Header().Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(sum[:]))
				default:
					t.Error(r.Method)
				}
			})
			b.Limit = 4
			err := b.Copy(t.Context(), disk, key)
			if checks.Load() != 1 || !errors.Is(err, tc.want) {
				t.Fatalf("checks=%d copy=%v, want one check and %v", checks.Load(), err, tc.want)
			}
		})
	}
	t.Run("before publication", testCopySource)
}

type copyStore struct {
	storage.Store
	*strings.Reader
	closeErr error
	closed   bool
}

func (s *copyStore) Open(context.Context, string) (io.ReadSeekCloser, error) { return s, nil }
func (s *copyStore) Close() error {
	s.closed = true
	return s.closeErr
}

func testCopySource(t *testing.T) {
	ctx := t.Context()
	disk, key := newDisk(t)
	b := testBucket(t, func(_ http.ResponseWriter, r *http.Request) { t.Errorf("unexpected %s", r.Method) })
	if err := b.Copy(ctx, disk, key); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	for _, limit := range []int64{0, math.MaxInt64} {
		b.Limit = limit
		if err := b.Copy(ctx, disk, key); !errors.Is(err, fs.ErrInvalid) {
			t.Fatal(limit, err)
		}
	}
	b.Limit = 3
	for _, data := range []string{"", "abcdef", "abc"} {
		src := &copyStore{Store: disk, Reader: strings.NewReader(data)}
		want := storage.ErrInvalidUpload
		if data == "abc" {
			src.closeErr = errors.New("failed close")
			want = src.closeErr
		}
		if err := b.Copy(ctx, src, key); !errors.Is(err, want) || !src.closed || src.Len() != max(0, len(data)-4) {
			t.Fatalf("copy %q: %v, closed=%t, unread=%d", data, err, src.closed, src.Len())
		}
	}
}
