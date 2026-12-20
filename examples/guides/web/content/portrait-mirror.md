# Copy a portrait to object storage

The shop has uploaded a portrait to a private bucket, but the connection
closed before the reply arrived. How can the next attempt tell whether
the right file is already there?

## Keep the original key {#key}

Start with the [shop’s portraits](/guides/portrait). Each upload gets a
fresh directory on disk. Use the same key in a private, S3-compatible
bucket. Give the shop its own prefix, such as `portraits/`. A portrait
with key `K` lives at `K/original` on disk and `portraits/K` in the bucket.
You can always rebuild the preview from the original.

Call `bucket.Copy(ctx, disk, key)` with the key from the account. The
bucket tries to create the object. If it already exists, Grail asks the
bucket for its size and SHA-256 checksum. A match counts as success.
A mismatch returns `storage.ErrInvalidUpload` and leaves both files intact.

## Rehearse a retry {#retry}

Create `photos/mirror_test.go`. A local HTTP server stands in for the
bucket, so you can rehearse the retry without a cloud account. The four
bytes in this test make it easy to try a different file of the same size.

```go
package photos

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/mbriggs/grail/storage"
)

func TestPortraitMirror(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	disk := storage.Disk{Root: root}
	key, err := disk.Reserve()
	if err != nil {
		t.Fatal(err)
	}
	if created, err := disk.Put(ctx, key, []byte("blue")); err != nil || !created {
		t.Fatal(created, err)
	}

	// The first attempt stored "blue". The bucket refuses to overwrite it.
	sum := sha256.Sum256([]byte("blue"))
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /portraits/"+key, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != "*" {
			t.Error("expected a create-only upload")
		}
		w.WriteHeader(http.StatusPreconditionFailed)
	})
	mux.HandleFunc("HEAD /portraits/"+key, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "4")
		w.Header().Set("ETag", `"version-1"`)
		w.Header().Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(sum[:]))
	})
	server := httptest.NewTLSServer(mux)
	defer server.Close()

	bucket := storage.Bucket{
		URL: server.URL, Transport: server.Client().Transport,
		Prefix: "portraits/", Limit: MaxBytes,
	}
	if err := bucket.Copy(ctx, disk, key); err != nil {
		t.Fatal(err)
	}
}
```

Run the test in the shop directory.

```bash
go test -count=1 -v ./photos -run '^TestPortraitMirror$'
```

The retry succeeds. Now change only the `"blue"` inside `sha256.Sum256`
to `"gold"` and run it again. The byte count and ETag still match the first
run, but the checksum differs. Look for `stored size or checksum does not match`.
Restore `"blue"` and rerun the test.

## Connect your bucket {#production}

Use your bucket’s HTTPS URL and an `http.RoundTripper` that signs requests
for that endpoint. The shop supplies the credentials and signing code.
Check that the service supports conditional PUT and HEAD with SHA-256
checksums. Try the same copy twice with a disposable key before moving
real portraits.

Set an operation deadline and limit concurrent copies. Each copy reads
one original into memory. `Limit` caps its size. A failed copy leaves
the seller’s local download available. Retry with the same key.

Run copies after the account change commits. If [cleanup](/guides/portrait-cleanup)
can run during a copy, check the reservation again afterward and reconcile
late uploads on the next pass. A mirror that follows deletions can lose
the same photo as the primary. Keep a separate backup.
