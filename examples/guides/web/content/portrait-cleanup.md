# Reclaim unused portraits

Replacing a portrait leaves the old image on disk. If a directory contains
only the original, should you remove it or rebuild its preview? Check which
account still uses the key.

## Rebuild a missing preview {#repair}

Start with the [shop’s portrait upload](/guides/portrait#store).
A seller can still download the original, but the preview returns 404.
Rebuild the preview from the original with `disk.Variant`. The shop does
this during maintenance so a download never has to decode a large image.

Add `photos/repair_test.go`. This test deletes the preview in a temporary
directory and checks the repaired file against the first one.

```go
package photos

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"testing"

	"github.com/mbriggs/grail/storage"
)

func TestRepairPreview(t *testing.T) {
	ctx := t.Context()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	disk := storage.Disk{Root: root}
	var original bytes.Buffer
	if err := png.Encode(&original, image.NewRGBA(image.Rect(0, 0, 640, 480))); err != nil {
		t.Fatal(err)
	}
	key, err := Store(ctx, disk, &original)
	if err != nil {
		t.Fatal(err)
	}
	path := key + "/" + preview
	before, err := root.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Remove(path); err != nil {
		t.Fatal(err)
	}

	_, err = disk.Variant(ctx, key, storage.Variant{
		Name: preview, Limit: MaxBytes, Transform: thumbnail,
	})
	if err != nil {
		t.Fatal(err)
	}
	after, err := root.ReadFile(path)
	if err != nil || !bytes.Equal(after, before) {
		t.Fatal("preview was not restored", err)
	}
}
```

```bash
go test -count=1 -v ./photos -run '^TestRepairPreview$'
```

Run the repair again and Grail reads the cached file. The name identifies
the transformation. If you change the size or format, choose a fresh name
such as `small-v2.png`. Retire the previous file only after all servers
stop requesting it.

## Decide when a file is safe to remove {#policy}

In the [SQLite portrait example](/guides/portrait), only `users.photo_key` can keep a portrait alive. Try a maintenance window. Stop the server and any workers that can write files or attach them to accounts. Keep them stopped from the first reference check through the last removal. Otherwise a seller could attach a key between those two operations.

Keep recent directories for a day in this example. If you issue upload grants, choose a cutoff older than the longest grant and any in-flight upload. A cutoff alone cannot exclude a concurrent attach.

## Prove which keys survive {#test}

Add `photos/sweep_test.go` in the SQLite shop. The test creates three empty directories under a temporary root and uses an isolated database. The one-day cutoff and the account lookup answer different questions.

| Directory | Last modified | Account reference | What happens |
| --- | --- | --- | --- |
| `current` | Two days ago | Yes | The callback finds the account and keeps the directory. |
| `replaced` | Two days ago | No | The callback removes the directory. |
| `recent` | Today | No | The sweep skips the directory before calling the callback. |

```go
package photos

import (
	"errors"
	"os"
	"testing"
	"time"

	"example.com/shop/db"
	"example.com/shop/domain"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/testdb"
	_ "modernc.org/sqlite"
)

func TestPortraitSweep(t *testing.T) {
	ctx := t.Context()
	db := testdb.SQLite(t, database.Migrations)
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	disk := storage.Disk{Root: root}
	reserve := func() string {
		t.Helper()
		key, err := disk.Reserve()
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	current, replaced, recent := reserve(), reserve(), reserve()
	now := time.Now()
	past := now.Add(-48 * time.Hour)
	for _, key := range []string{current, replaced} {
		if err := root.Chtimes(key, past, past); err != nil {
			t.Fatal(err)
		}
	}
	u := domain.Users
	_, err = u.Create(ctx, db, u.EmailAddress.Set("seller@example.org"),
		u.PasswordDigest.Set("unused"), u.PhotoKey.Set(current))
	if err != nil {
		t.Fatal(err)
	}

	err = disk.Sweep(now.Add(-24*time.Hour), func(key string) error {
		used, err := u.Where(u.PhotoKey.Eq(key)).Exists(ctx, db)
		if err != nil || used {
			return err
		}
		return disk.Remove(ctx, key)
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{current, recent} {
		if _, err := root.Stat(key); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := root.Stat(replaced); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected the replaced directory to be gone, got %v", err)
	}
}
```

Run the test from the shop directory.

```bash
go test -count=1 -v ./photos -run '^TestPortraitSweep$'
```

[Disk.Sweep](https://pkg.go.dev/github.com/mbriggs/grail/storage#Disk.Sweep) skips the recent reservation. The callback protects the current portrait and stops on a database error. For the replaced portrait, `disk.Remove` deletes the reservation, the original and every preview. Grail also removes old staging files from surviving directories.

## Before running on real files {#operations}

Start with a dry run that counts candidates instead of calling `disk.Remove`. Use a copy of the directory if you need a completely read-only rehearsal, since the sweep itself cleans staging files. Check the count and your backups before allowing removal. If another table starts referencing portraits, check it in the callback too. A large shop may need an index on `photo_key` since each old key costs a lookup.
