# Give each account a private portrait

Let a seller upload an image, view a small preview and download the original. The signed-in account decides which portrait the server can read.

## Prepare the shop {#prepare}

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

Check that the column allows NULL for accounts without a portrait.

## Store the original and preview {#store}

Create `photos/store.go`. The shop chooses the file limit, the preview size and the filenames. Grail’s disk store reserves a key and publishes each complete file without overwriting an existing one.

This helper accepts an image up to 1 MiB. It publishes the original
only after a successful decode, then stores a PNG preview. Limit concurrent
decodes separately since a small JPEG can expand to millions of pixels.

```go
package photos

import (
    "bytes"
    "io"

    "github.com/mbriggs/grail/storage"
)

const MaxBytes = 1 << 20

func Store(disk storage.Disk, src io.Reader) (string, error) {
    key, err := disk.Reserve()
    if err != nil {
        return "", err
    }
    var preview []byte
    check := func(r io.Reader, size int64) error {
        data := make([]byte, size)
        if _, err := io.ReadFull(r, data); err != nil {
            return err
        }
        preview = storage.Thumbnail(data, 256, 256)
        if preview == nil {
            return storage.ErrInvalidUpload
        }
        return nil
    }
    if _, err := disk.Publish(key, "original", src, MaxBytes, check); err != nil {
        return "", err
    }
    _, err = disk.Publish(key, "small.png", bytes.NewReader(preview), int64(len(preview)), nil)
    if err != nil {
        return "", err
    }
    return key, nil
}
```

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
	root, err := os.OpenRoot("private")
	if err != nil {
		return nil, err
	}
	defer root.Close()
	key, err := photos.Store(storage.Disk{Root: root}, f)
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
		root, err := os.OpenRoot("private")
		if err != nil {
			return err
		}
		defer root.Close()
		name := "original"
		if c.Query.Has("small") {
			name = "small.png"
		}
		f, err := root.Open(*u.PhotoKey + "/" + name)
		if err != nil {
			return err
		}
		defer f.Close()
		if name == "small.png" {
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

```html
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
bin/grail server
```

Sign in and open `/session`. Upload a small PNG. Download should return identical
bytes. Visit `/portrait?small` to see the generated PNG preview.
A second account with no portrait should receive 404. Try a text
file to get 422 and verify that the first image is intact. A request
over the multipart limit returns 413 before the controller runs. A file
over 1 MiB that fits inside that request limit gets 400 from the action.

## Resume a download {#ranges}

From the signed-in browser, request `/portrait` with `Range: bytes=0-7`. The server returns 206 and the eight bytes of the PNG signature. The `Content-Range` header gives the total size. An original downloads as an attachment even if its filename suggests an image. Request two ranges together and the server returns 416. Grail accepts one range per request.

## Plan cleanup {#cleanup}

Publishing the files and committing the user row are separate operations. A failed save or a replacement can leave an unused directory. Try [reclaiming unused portraits](/guides/portrait-cleanup) in a temporary directory. Before deploying, decide how long an upload may be in flight and how to exclude concurrent attachments. Only remove a key after checking every reference under that exclusion. See [Disk.Sweep](https://pkg.go.dev/github.com/mbriggs/grail/storage#Disk.Sweep) for the callback contract.
