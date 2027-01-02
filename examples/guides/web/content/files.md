# Files and uploads

Take in a file, check it, and show it only to the right people.

The examples give a post of the [finished blog](/guides/blog-subscribers) a cover photo. Other kinds of files work the same way, and [one section](#other) says what’s different.

## Decide where files live {#where}

The file goes on disk, and the database keeps only its name there, the key.

| Keep files | When |
| --- | --- |
| In a private folder | You have one server. It’s the simplest, and what you’ll do here. |
| In a private bucket, such as Amazon S3 | You have several servers, or more files than fit on one. See [Use a bucket](#bucket). |
| In the database | They’re few and small, such as icons. They’re then saved and backed up with everything else. |

Don’t put uploads in `web/assets`. Everybody can read that folder, and it’s built into your program.

```bash
grail generate migration AddCoverToPosts cover_key:string:index
grail db:migrate
mkdir -p tmp/covers && chmod 700 tmp/covers
```

If `/tmp/` isn’t in your `.gitignore` yet, add it.

## Store a photo {#store}

Create `covers/covers.go`.

```go
// Package covers keeps the cover photos of posts.
package covers

import (
	"cmp"
	"context"
	"errors"
	"os"

	"github.com/mbriggs/grail/storage"
	"golang.org/x/sync/semaphore"
)

// MaxBytes is the largest photo that an author can send.
const MaxBytes = 5 << 20

// page is the picture on the post's page. Change its name when you change its size.
var page = storage.Variant{
	Name: "page-800.png", Limit: MaxBytes,
	Workers: semaphore.NewWeighted(2), // How many photos are opened at once.
	Transform: func(photo []byte) ([]byte, error) {
		image, err := storage.DecodeImage(photo)
		if errors.Is(err, storage.ErrImageTooLarge) {
			return nil, err
		} else if err != nil {
			return nil, storage.ErrInvalidUpload
		}
		return image.Thumbnail(800, 800), nil
	},
}

// Open returns the folder with the covers. Close its Root when you're done.
func Open() (storage.Disk, error) {
	root, err := os.OpenRoot(cmp.Or(os.Getenv("COVERS_DIR"), "tmp/covers"))
	return storage.Disk{Root: root}, err
}

// Store keeps the photo under a new key, and makes the picture for the page.
func Store(ctx context.Context, photo []byte) (string, error) {
	disk, err := Open()
	if err != nil {
		return "", err
	}
	defer disk.Root.Close()
	key, err := disk.Reserve()
	if err != nil {
		return "", err
	}
	if _, err := disk.Put(ctx, key, photo); err != nil {
		return "", err
	}
	if _, err := disk.Variant(ctx, key, page); err != nil {
		return "", errors.Join(err, disk.Remove(ctx, key)) // It wasn't a photo.
	}
	return key, nil
}

// Page returns the picture for the page.
func Page(ctx context.Context, key string) ([]byte, error) {
	disk, err := Open()
	if err != nil {
		return nil, err
	}
	defer disk.Root.Close()
	return disk.Variant(ctx, key, page)
}
```

`Reserve` makes a folder with a random name, the key. Nothing in there ever changes. A new photo gets a new key, so nobody can read a file that’s half replaced.

`DecodeImage` reads PNG, JPEG, GIF and WebP, whatever the file is called, and returns an error for anything else. That’s the check that the file is a photo. It opens photos of up to 50 megapixels as phones take them, and other pictures of up to 16, because those take more memory. `Thumbnail` fits the photo into a square of 800 pixels, turned the right way up.

`Variant` makes the small picture once and keeps it beside the original. If it’s missing later, the next visitor’s request makes it again. An open photo takes a lot of memory, so `Workers` lets the others wait.

## Add the field to the form {#form}

In `domain/post/input.go`, add two fields to `Input`, and import `mime/multipart`.

```go
Cover    *multipart.FileHeader // What the author chose, or nil.
CoverKey *string               // Set once the photo is stored.
```

In `apply`, before `return row`, keep the old cover unless there’s a new one.

```go
if in.CoverKey != nil {
	row.CoverKey = in.CoverKey
}
```

Now the controller, `web/controllers/posts/posts_controller.go`. Replace the line `var postFields = …` and import `net/http` and `example.com/blog/covers`.

```go
var postColumns = web.RecordForm[domain.Post, post.Input]("post")

// postFields adds the cover, which isn't a column.
func postFields(target web.FormTarget, row domain.Post, r *http.Request) (web.Form[domain.Post], post.Input) {
	f, in := postColumns(target, row, r)
	in.Cover = f.File("cover", "Cover photo", covers.MaxBytes)
	return f, in
}
```

Your templates stay as they are. `f.Rows()` shows the new field, and `FormWith` sends the form in the format that files need.

In `save`, add this after `f.AddErrors(in.Validate())`. Import `errors`, `github.com/mbriggs/grail/model` and `github.com/mbriggs/grail/storage`.

```go
if f.OK() && in.Cover != nil {
	if id != 0 {
		if _, err := c.find(ctx, id); err != nil {
			return nil, err
		}
	}
	photo, err := web.ReadUpload(in.Cover)
	if err != nil {
		return nil, err
	}
	key, err := covers.Store(ctx, photo)
	tooLarge := errors.Is(err, storage.ErrImageTooLarge)
	if tooLarge || errors.Is(err, storage.ErrInvalidUpload) {
		message := "Choose a PNG, JPEG, GIF or WebP photo."
		if tooLarge {
			message = "This photo has too many pixels. Make it smaller and try again."
		}
		var errs model.Errors[domain.Post]
		errs.Import("", model.Issue{Field: "cover", Code: "invalid_file", Message: message})
		f.AddErrors(errs)
	} else if err != nil {
		return nil, err
	}
	in.CoverKey = &key
}
```

`Import` puts the message beside the field. `errs.Add` can’t here, since it takes a column. `find` makes sure that it’s the author’s own post before you open a large file for them. The photo is stored only when the rest of the form is right. The file comes first and the post second, so a post never names a file that isn’t there. If saving the post fails, the file is left over, and you’ll [clean it up](#cleanup) later.

A browser can’t fill in a file again. If the title was missing, the author has to choose the photo once more.

## Limit what people can send {#limits}

A form may be 64 KiB unless you say otherwise, far too small for a photo. In `web/resources.go`, import `example.com/blog/covers` and replace the last line of `registerResources`.

```go
return web.FormProtection{
	SessionCookie:     controllers.SessionCookie,
	MaxMultipartBytes: covers.MaxBytes + 64<<10,
	MaxUploads:        2,
}, nil
```

- `MaxMultipartBytes` is for the whole form, so it has room for the text beside the photo. A larger form gets a plain 413 page. A photo that’s only a little too large comes back with a message beside the field.
- `MaxUploads` is how many forms with files run at the same time. A photo of 5 MB can take over 100 MB of memory while it’s opened, so multiply before you raise it. One visitor gets at most half of the places. Whoever comes when there’s none left gets a 503 and can try again.

The server stops reading after 30 seconds. If your authors send large files over slow connections, set `UploadTime`.

## Show it to the right people {#show}

Add an action to the same controller.

```go
// Cover follows the post. Whoever may read one may see the other.
func (c *PostsController) Cover(ctx context.Context, id int64) (web.Response, error) {
	post, err := c.read(ctx, id)
	if err != nil {
		return nil, err
	}
	if post.CoverKey == nil {
		return web.Head(404), nil
	}
	picture, err := covers.Page(ctx, *post.CoverKey)
	if err != nil {
		return nil, err
	}
	return func(w http.ResponseWriter) error {
		storage.Preview(picture)(w, c.Request)
		return nil
	}, nil
}
```

Add it to the `Member` list in `Actions`.

```go
"GET cover": web.WithID((*PostsController).Cover),
```

Readers aren’t signed in, so add `"GET cover"` to the public actions in `Filters`.

```go
{Skip: "sign_in", Only: []string{"Index", "Show", "POST comments", "GET cover"}},
```

`c.read` finds only what this visitor may see, so the photo of a draft is as private as the draft. The address holds the ID of the post, never the key. Browsers don’t keep a copy, which suits drafts.

In `show.html.grail`, put the picture under the title.

```grail
{% if data.CoverKey != nil %}<img src="{{ view.Paths.Nested(data.ID, "cover") }}" alt="" style="max-width: 100%">{% end %}
```

An empty `alt` says that the picture is decoration. If yours tell the reader something, add a column for a description and ask for it in the form.

Run `grail server`, edit a post and choose a photo.

## Take it away again {#remove}

An empty file field means “keep the cover”, so taking it away needs a button of its own. Add this action, and `"DELETE cover": web.WithID((*PostsController).RemoveCover),` to the `Member` list.

```go
func (c *PostsController) RemoveCover(ctx context.Context, id int64) (web.Response, error) {
	n, err := c.own().Where(domain.Posts.ID.Eq(id)).UpdateAll(ctx, c.DB, domain.Posts.CoverKey.Null())
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return web.Head(404), nil
	}
	return c.Redirect(c.Paths.Show(id)), nil
}
```

Put the button in `edit.html.grail`, below the form.

```grail
{{ ButtonTo("Remove the cover", view.Paths.Nested(data.ID, "cover"), method: "delete") }}
```

The file itself stays for now.

## Accept other files {#other}

For a PDF or a recording, don’t make a picture, and don’t believe the name or type that the browser sends. Look at the file.

```go
file, err := storage.OpenUpload(in.Cover)
if err != nil {
	return nil, err
}
defer file.Close()
kind, err := file.MediaType()
```

`kind` comes from the first bytes, such as `application/pdf`. Allow the few that you need.

Send a file like this back with `storage.ServeDownload(w, c.Request, name, file)`. Return it in `web.Stream`, and open and close the file in there, so that a large one isn’t held in memory. The browser then saves it instead of opening it. That matters, because an HTML or SVG file that opens on your own site can act as the person looking at it. `storage.Preview` is only for pictures that your application made itself.

Work that takes more than a second or two, such as converting a video, belongs in a [job](/guides/jobs). Store the original, queue a job with the record’s ID, and show the result when it’s there. The [storage/media package](https://pkg.go.dev/github.com/mbriggs/grail/storage/media) makes previews of sound and video.

## Clean up old files {#cleanup}

A replaced photo stays on disk, and so does the photo of a deleted post. Removing them on the spot is risky, since the change in the database could still fail. Sweep once a day instead.

```bash
grail generate job domain SweepCovers --every "0 4 * * *"
```

In `domain/sweep_covers_job.go`, import `time` and `example.com/blog/covers`, and replace `Run`.

```go
func (j SweepCoversJob) Run(ctx context.Context, id int64, args SweepCoversArgs) error {
	disk, err := covers.Open()
	if err != nil {
		return err
	}
	defer disk.Root.Close()
	yesterday := time.Now().AddDate(0, 0, -1)
	return disk.Sweep(yesterday, func(key string) error {
		used, err := Posts.Where(Posts.CoverKey.Eq(key)).Exists(ctx, j.DB)
		if err != nil || used {
			return err
		}
		return disk.Remove(ctx, key)
	})
}
```

Files younger than a day are left alone, because an author may be saving their post right now, and no save takes that long. If yours could, sweep less often and keep files for longer. An older file that no post names can go, since a key is only ever given to the post it was uploaded for. If another table ever uses these files too, ask that one as well before you remove anything.

The command also wrote a test for the job and one for the worker. Both need a folder now, so add this as the first line of each.

```go
t.Setenv("COVERS_DIR", t.TempDir())
```

## Test an upload {#test}

`webtest.Multipart` sends a form with files. Save this as `web/covers_test.go`.

```go
package web_test

import (
	"bytes"
	"image"
	"image/png"
	"net/http/httptest"
	"net/url"
	"testing"

	"example.com/blog/web"
	"github.com/mbriggs/grail/web/webtest"
)

func TestCover(t *testing.T) {
	t.Setenv("COVERS_DIR", t.TempDir())
	db := requestDB(t)
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	reader := webtest.New(t, handler, "https://blog.example")
	ada := signedIn(t, db, reader, "ada@example.org")
	send := func(name string, data []byte, status int) *httptest.ResponseRecorder {
		t.Helper()
		post := url.Values{"post[title]": {"Herons"}, "post[body]": {"They are back."}}
		fields := ada.FormValues(ada.Get("/posts/new", 200), "/posts", post)
		photo := webtest.File{Field: "post[cover]", Name: name, Data: data}
		return ada.Do(webtest.Multipart(t, "/posts", fields, photo), status)
	}

	webtest.AssertText(t, send("heron.png", []byte("not a photo"), 422), "Choose a PNG, JPEG, GIF or WebP photo.")

	var photo bytes.Buffer
	if err := png.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 1600, 900))); err != nil {
		t.Fatal(err)
	}
	path := send("heron.png", photo.Bytes(), 303).Header().Get("Location")
	ada.Get(path+"/cover", 200)
	reader.Get(path+"/cover", 404)

	ada.Press(path, "Publish", nil, 303)
	size, err := png.DecodeConfig(reader.Get(path+"/cover", 200).Body)
	if err != nil || size.Width != 800 || size.Height != 450 {
		t.Fatal(size, err)
	}
}
```

```bash
go test ./domain ./web ./cmd/worker
```

## Put it on your server {#production}

Set `COVERS_DIR` to a folder that survives a release, such as `/var/lib/blog/covers`, for both the web server and the worker. Create it before you start them, and let only their user read it.

`grail db:backup` copies the database, not your files. Copy the folder too, after the database. Files never change, so a file added in between does no harm. Stop the worker while you copy, because the sweep could remove a file that your copy of the database still names.

```bash
grail db:backup tmp/backup-1.sqlite3
tar -czf tmp/covers-1.tar.gz -C "${COVERS_DIR:-tmp/covers}" .
```

Then try both copies together, as in [Back it up, and check the backup](/guides/blog-deploy#backup).

## Use a bucket {#bucket}

`storage.Bucket` talks to Amazon S3 and services that work like it. It has the same `Put`, `Open`, `Stat` and `Remove` as the folder, but there’s more to do yourself.

- You write its `Transport`, which adds your credentials to each request. Grail doesn’t include one. Amazon’s Go SDK has the signing itself, in its package `aws/signer/v4`.
- There’s no `Reserve`, `Variant` or `Sweep`. You make the key, store the small picture under a key of its own, and get all names for a sweep from `bucket.Keys`.
- A bucket can be slow or away, and the connection can break after a file has arrived. Give each call a deadline with `context.WithTimeout`, and note the key in the database before you upload, so that you can check and try again.

Keep the bucket private, and let your action check who’s asking, as it does now. `bucket.ServeDownload` fetches a file and passes it on. It holds what the visitor asked for in memory until then, so limit how many run at once.

With very large files, you may not want them to go through your server at all. A browser can [send them straight to the bucket](https://github.com/mbriggs/grail/blob/main/storage/README.md#direct-browser-uploads).

## Where to go next {#next}

- [Rich text](/guides/rich-text#pictures) says what pictures inside a text need.
- [Back up and restore](/guides/backup#files) copies the files along with the database.
- The [storage package](https://github.com/mbriggs/grail/blob/main/storage/README.md) lists everything it can do.
