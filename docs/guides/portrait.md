# Give each account a private portrait

Start with [authentication](../../cmd/grail/README.md) in the
`example.com/shop` app. The current session supplies the user ID.
Each account can upload and download its own original. The server
buffers files up to 1 MiB. Use a streaming handler for larger downloads.

## Prepare the shop

Run these commands from the shop root on either engine. Use a private
directory outside any public file tree. Keep it out of version control.

```sh
mkdir -m 700 private
echo /private/ >> .gitignore
bin/grail g migration AddPhotoKeyToUsers photo_key:string
bin/grail db:prepare
bin/grail db:generate
if [ -n "$GRAIL_APP_TEST_URL" ]; then
    DATABASE_URL="$GRAIL_APP_TEST_URL" bin/grail db:prepare
fi
```

Check that the column allows NULL for accounts without a portrait.
Copy [the local disk helper](../../storage/README.md#local-disk) into
`photos/store.go`. Add the following file at `web/controllers/users/portrait_controller.go`.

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
		return web.Head(400), nil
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
		return web.Head(422), nil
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

## Register the actions and form

In `web/routes.go`, import `"example.com/shop/web/controllers/users"`.
Add this line before the `// grail:resources` marker inside `Routes`.
Keep the marker. Both actions inherit the generated sign-in filter.

```go
web.NewRoutes(mux).Resource("portrait", users.Portrait(application(db)))
```

## Limit portrait uploads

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

Append this to
`web/views/session/show.html.grail`.

```html
{% render "shared/form", view.Submission("/portrait", "POST").WithFiles() do %}
  <input type="file" name="portrait">
  <button>Upload</button>
{% end %}
<a href="/portrait">Download</a>
```

Run `go mod tidy`, `go test ./...` and `bin/grail server`. Sign in and
open `/session`. Upload a small PNG. Download should return identical
bytes. Visit `/portrait?small` to see the generated PNG preview.
A second account with no portrait should receive 404. Try a text
file to get 422 and verify that the first image is intact. A request
over the multipart limit returns 413 before the controller runs. A file
over 1 MiB that fits inside that request limit gets 400 from the action.

A failed save or a replacement can leave an unused directory. Plan
[cleanup](../../storage/README.md#cleanup) before deploying. Do not
delete an old key while another transaction can still attach it.
