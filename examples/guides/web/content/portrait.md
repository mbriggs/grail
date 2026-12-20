# Give each account a private portrait

Let sellers upload a portrait, preview it and download the original. Two sellers can open the same URL and see different images.

## Prepare the shop {#prepare}

When a seller visits `/portrait`, the server looks up the file using the account in the session.

Start with the [authenticated SQLite shop](/guides/authentication#seller). For the PostgreSQL shop, substitute `example.com/pgshop` for `example.com/shop` in the imports and set `GRAIL_APP_TEST_URL` to your test database. Stop the server. Run these commands in the shop directory. Only the server should write to the private directory. Use a filesystem that supports hard links.

```bash
mkdir -m 700 private
echo /private/ >> .gitignore
bin/grail g migration AddPhotoKeyToUsers photo_key:string
bin/grail db:prepare
if [ -n "$GRAIL_APP_TEST_URL" ]; then
    DATABASE_URL="$GRAIL_APP_TEST_URL" bin/grail db:prepare
fi
```

Check that the column allows NULL for accounts without a portrait. When you start the server below, you’ll give it the absolute path to the directory you just created. That keeps downloads working if you move the binary.

## Store the original and preview {#store}

Create `photos/store.go`. The shop accepts an image up to 1 MiB and makes
a PNG that fits inside a 256-pixel square. A JPEG can expand to millions
of pixels, so the shop limits concurrent uploads [below](#limit-portrait-uploads).

Make the preview before reserving a directory. A text file renamed to
`portrait.png` then leaves no empty portrait directory behind. Each upload
gets a new key. The shop writes both files before attaching that key to the account.

```go
package photos

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/mbriggs/grail/storage"
)

const MaxBytes = 1 << 20
const preview = "small.png"

func OpenDisk() (storage.Disk, error) {
	dir := os.Getenv("PORTRAIT_DIR")
	if !filepath.IsAbs(dir) {
		return storage.Disk{}, errors.New("set PORTRAIT_DIR to an absolute path")
	}
	root, err := os.OpenRoot(dir)
	return storage.Disk{Root: root}, err
}

func thumbnail(data []byte) ([]byte, error) {
	png := storage.Thumbnail(data, 256, 256)
	if png == nil {
		return nil, storage.ErrInvalidUpload
	}
	return png, nil
}

func Store(ctx context.Context, disk storage.Disk, src io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(src, MaxBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > MaxBytes {
		return "", storage.ErrInvalidUpload
	}
	png, err := thumbnail(data)
	if err != nil {
		return "", err
	}
	key, err := disk.Reserve()
	if err != nil {
		return "", err
	}
	if _, err := disk.Put(ctx, key, data); err != nil {
		return "", err
	}
	_, err = disk.Publish(key, preview, bytes.NewReader(png), MaxBytes, nil)
	return key, err
}

func Open(ctx context.Context, disk storage.Disk, key string, small bool) (io.ReadSeekCloser, error) {
	if !small {
		return disk.Open(ctx, key)
	}
	if !disk.Owns(key) {
		return nil, os.ErrInvalid
	}
	return disk.Root.Open(key + "/" + preview)
}
```

`Reserve` creates a private directory. Only this request knows the new
key, so it can publish both files without competing with another upload.
For a [copy that can race with another writer](/guides/portrait-mirror),
check which bytes won. `Owns` checks the shape of a key. The controller
must still check who can read it.

## Check the account {#controller}

Add `web/controllers/users/portrait_controller.go`. Both actions look up the current account. Neither takes a user ID or storage key from the URL. Keep the two filenames fixed so callers can request only the original or the preview.

```go
package users

import (
	"context"
	"errors"
	"net/http"
	"os"

	"example.com/shop/domain"
	"example.com/shop/photos"
	"example.com/shop/web/controllers"
	"github.com/mbriggs/grail/storage"
	"github.com/mbriggs/grail/web"
)

type PortraitController struct{ controllers.ApplicationController }

func Portrait(app controllers.ApplicationController) web.Actions {
	return web.BindActions(PortraitController{app}, web.Methods[*PortraitController]{
		Create: (*PortraitController).Create,
		Show:   (*PortraitController).Show,
	}, web.HTMLOnly)
}

func (c *PortraitController) Create(ctx context.Context) (web.Response, error) {
	u, err := domain.Users.Find(ctx, c.DB, c.UserID)
	if err != nil {
		return nil, err
	}
	part, ok := web.SingleFile(c.Request, "portrait", photos.MaxBytes)
	if !ok || part == nil {
		return web.RenderText("Choose one image up to 1 MiB.", 400), nil
	}
	f, err := part.Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	disk, err := photos.OpenDisk()
	if err != nil {
		return nil, err
	}
	defer disk.Root.Close()
	key, err := photos.Store(ctx, disk, f)
	if errors.Is(err, storage.ErrInvalidUpload) {
		return web.RenderText("Choose a readable image. Your portrait is unchanged.", 422), nil
	}
	if err != nil {
		return nil, err
	}
	u.PhotoKey = &key
	if _, err = domain.Users.Save(ctx, c.DB, u); err != nil {
		return nil, err
	}
	return c.Redirect("/session"), nil
}

func (c *PortraitController) Show(ctx context.Context) (web.Response, error) {
	u, err := domain.Users.Find(ctx, c.DB, c.UserID)
	if err != nil {
		return nil, err
	}
	if u.PhotoKey == nil {
		return web.Head(404), nil
	}
	return func(w http.ResponseWriter) error {
		disk, err := photos.OpenDisk()
		if err != nil {
			return err
		}
		defer disk.Root.Close()
		small := c.Query.Has("small")
		f, err := photos.Open(ctx, disk, *u.PhotoKey, small)
		if errors.Is(err, os.ErrNotExist) {
			w.WriteHeader(http.StatusNotFound)
			return nil
		}
		if err != nil {
			return err
		}
		defer f.Close()
		if small {
			storage.ServePNG(w, c.Request, f)
		} else {
			storage.ServeDownload(w, c.Request, "portrait", f)
		}
		return nil
	}, nil
}
```

## Register the actions and form {#routes}

In `web/routes.go`, import `"example.com/shop/web/controllers/users"`.
Add this line before the `// grail:resources` marker inside `Routes`.
Keep the marker. Both actions inherit the generated sign-in filter.

```go
web.NewRoutes(mux).Resource("portrait", users.Portrait(application(db)))
```

## Limit portrait uploads {#limit-portrait-uploads}

In `web/routes.go`, import `"example.com/shop/photos"` and replace the
existing form protection literal. Keep its `.Handler(...)` call.

```go
web.FormProtection{
	SessionCookie: controllers.SessionCookie,
	MaxMultipartBytes: photos.MaxBytes + (64 << 10),
	MaxUploads: 2,
}
```

The extra 64 KiB covers multipart headers and the form token. Ordinary
URL-encoded forms keep their 64 KiB limit. Each handler admits two file
uploads at a time after CSRF checks. A third gets 503 with `Retry-After: 1`.
Choose the slot count for the memory each image decode can use.

Append this to `web/views/session/show.html.grail`.

```grail
{% render "shared/form", view.Submission("/portrait", "POST").WithFiles() do %}
	<label>Portrait <input type="file" name="portrait" required></label>
	<button>Upload</button>
{% end %}
<a href="/portrait">Download</a>
```

## Check the upload {#verify}

```bash
go mod tidy
go test ./...
export PORTRAIT_DIR="$PWD/private"
bin/grail server
```

Sign in and open `/session`. Upload a small PNG. Download should return identical
bytes. Visit `/portrait?small` to see the generated PNG preview.

Follow [Create your first seller](/guides/authentication#seller) again with a different email address. Open a private browser window and sign in with that second account. Visit `/portrait`. You should get 404. Return to the first window, upload a text file and look for 422 in the Network panel. Download the original again to check that the rejected upload left it intact.

A request over the multipart limit returns 413 before the controller runs. A file
over 1 MiB that fits inside that request limit gets 400 from the action.

## Diagnose a missing image {#missing}

If the preview returns 404, try downloading the original. A working download means the account still has a portrait. You can [rebuild the preview](/guides/portrait-cleanup#repair) from the original. If both files are missing, check the account’s `photo_key` and the directory it names.

The controller opens the private directory for each upload or download and closes it when the request ends. A missing directory or a permission error needs the operator’s attention. The controller reports those errors even when it would return 404 for a missing file inside the directory.

## Resume a download {#ranges}

In the first window, open the console on `/session` and run `await fetch("/portrait", {headers: {Range: "bytes=0-7"}})`. Inspect the request in the Network panel. The server returns 206 and the eight bytes of the PNG signature. The `Content-Range` header gives the total size. An original downloads as an attachment even if its filename suggests an image. Request two ranges together and the server returns 416. Grail accepts one range per request.

## Plan cleanup {#cleanup}

Publishing the files and committing the user row are separate operations. A failed save or a replacement can leave an unused directory. Try [reclaiming unused portraits](/guides/portrait-cleanup) in a temporary directory. Before deploying, decide how long an upload may be in flight and how to exclude concurrent attachments. Only remove a key after checking every reference under that exclusion. See [Disk.Sweep](https://pkg.go.dev/github.com/mbriggs/grail/storage#Disk.Sweep) for the callback contract.
