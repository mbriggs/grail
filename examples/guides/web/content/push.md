# Push notifications

Tell people something while your site is closed.

A push notification appears on a phone or computer even if no page of yours is open. The browser’s maker delivers it, so you send it to a server at Google, Apple, Mozilla or Microsoft. If a page only has to change while somebody looks at it, use [live updates](/guides/updates) instead.

Three pieces work together: a script that asks for permission, a small script that runs in the background and shows the notification, and a job that sends it. It all needs HTTPS. `localhost` works too.

## Create the keys {#keys}

The browser only accepts notifications that are signed with your key. Make a pair once. Save this as `cmd/push-keys/main.go`, run it with `go run ./cmd/push-keys`, and put the two values into the environment.

```go
package main

import (
	"fmt"

	"github.com/mbriggs/grail/webpush"
)

func main() {
	public, private, err := webpush.GenerateKey()
	if err != nil {
		panic(err)
	}
	fmt.Printf("PUSH_PUBLIC_KEY=%s\nPUSH_PRIVATE_KEY=%s\n", public, private)
}
```

The web server needs the public key and the worker needs the private one. Keep both for good. With a new pair, everyone has to turn notifications on again.

## Save each device {#devices}

Somebody with a phone and a laptop has two subscriptions. Each one has an address at the push service and two keys.

```bash
grail generate model Device user:references endpoint:string:uniq p256dh:string auth:string
```

Write `NOT NULL` after the three text columns in the new migration, and run `grail db:migrate`. Then save this as `domain/push.go`.

```go
package domain

import (
	"context"
	"errors"

	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/webpush"
)

// PushServices are the servers that browsers use.
var PushServices = webpush.Providers{Domains: []string{
	"fcm.googleapis.com", "jmt17.google.com", "updates.push.services.mozilla.com",
	"web.push.apple.com", "notify.windows.com",
}}

var ErrPushService = errors.New("unknown push service")

func AddDevice(ctx context.Context, db record.DB, device Device) (Device, error) {
	if err := PushServices.Check(device.Endpoint); err != nil {
		return Device{}, ErrPushService
	}
	return record.Transaction(ctx, db, func(tx record.Tx) (Device, error) {
		d := Devices
		// Somebody else may have used this browser before.
		if _, err := d.Where(d.Endpoint.Eq(device.Endpoint)).DeleteAll(ctx, tx); err != nil {
			return Device{}, err
		}
		return d.Create(ctx, tx, d.UserID.Set(device.UserID), d.Endpoint.Set(device.Endpoint),
			d.P256dh.Set(device.P256dh), d.Auth.Set(device.Auth))
	})
}
```

The address comes from the browser, and your worker will send requests to it. So accept only the services you know. An entry also covers the names below it.

The controller reads what the browser sends. Save it as `web/controllers/devices/devices_controller.go`.

```go
package devices

import (
	"context"
	"errors"
	"net/http"

	"example.com/blog/domain"
	"example.com/blog/web/controllers"
	"github.com/mbriggs/grail/web"
)

type DevicesController struct {
	controllers.ApplicationController
}

func Actions(app controllers.ApplicationController) web.Actions {
	c := DevicesController{ApplicationController: app}
	return web.BindActions(c, web.Methods[*DevicesController]{Create: (*DevicesController).Create})
}

func (c *DevicesController) Create(ctx context.Context) (web.Response, error) {
	sent, err := web.ReadJSON[struct {
		Endpoint string `json:"endpoint"`
		Keys     struct {
			P256dh string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
	}](c.Request, 8<<10)
	if err != nil {
		return nil, err
	}
	_, err = domain.AddDevice(ctx, c.DB, domain.Device{
		UserID: c.UserID, Endpoint: sent.Endpoint, P256dh: sent.Keys.P256dh, Auth: sent.Keys.Auth,
	})
	if errors.Is(err, domain.ErrPushService) {
		return web.Head(http.StatusUnprocessableEntity), nil
	}
	return web.Head(http.StatusCreated), err
}
```

Add its route to `web/resources.go`.

```go
web.NewRoutes(mux).Resources("devices", "id", devices.Actions(app))
```

## Ask for permission {#ask}

Ask when somebody clicks a button, not when the page loads. Browsers hide questions that come from nowhere, and a “no” is hard to take back. Save this as `web/assets/controllers/push_controller.js`. It needs [Stimulus](/guides/assets#stimulus) and the [form token in the layout](/guides/assets#fetch).

```js
import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  static targets = ["status"]
  static values = { key: String }

  async enable() {
    try {
      this.statusTarget.textContent = await this.subscribe()
    } catch {
      this.statusTarget.textContent = "That didn’t work. Try again later."
    }
  }

  async subscribe() {
    if (!("PushManager" in window)) return "This browser can’t show notifications here."
    if (await Notification.requestPermission() !== "granted") return "Notifications are blocked in your browser’s settings."
    await navigator.serviceWorker.register("/service-worker.js")
    const worker = await navigator.serviceWorker.ready
    const subscription = await worker.pushManager.subscribe({
      userVisibleOnly: true,
      applicationServerKey: this.keyValue,
    })
    const response = await fetch("/devices", {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-CSRF-Token": document.querySelector("meta[name=csrf-token]").content,
      },
      body: JSON.stringify(subscription),
    })
    if (!response.ok) throw new Error(response.statusText)
    return "You’ll hear from us on this device."
  }
}
```

Put the button on a page for people who are signed in, such as `web/views/session/show.html.grail`.

```grail
<div data-controller="push" data-push-key-value="{{ view.PushKey() }}">
	<button type="button" data-action="push#enable">Turn on notifications</button>
	<p role="status" data-push-target="status"></p>
</div>
```

`PushKey` is a method in `web/controllers/application_controller.go`.

```go
func (*ApplicationController) PushKey() string { return os.Getenv("PUSH_PUBLIC_KEY") }
```

On an iPhone or iPad, this only works after somebody has added your site to the Home Screen. Say so on the page.

## Show the notification {#worker}

The background script is called a service worker. Save it as `web/service-worker.js`.

```js
self.addEventListener("push", event => {
  const { title, body, path } = event.data.json()
  event.waitUntil(self.registration.showNotification(title, { body, data: { path } }))
})

self.addEventListener("notificationclick", event => {
  event.notification.close()
  event.waitUntil(self.clients.openWindow(event.notification.data.path))
})
```

Always show something. A browser that gets a push and sees no notification takes the permission away.

The script has to be at the top of your site, not under `/assets/`. Embed it along with the other files in `web/views.go`.

```go
//go:embed all:views assets service-worker.js
```

Then serve it in `web/routes.go`, next to the other public routes.

```go
public.HandleFunc("GET /service-worker.js", func(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFileFS(w, r, files, "service-worker.js")
})
```

In the same file, allow it in the script policy by adding `Worker: "/service-worker.js"` to `web.ScriptPolicy`.

## Send it {#send}

Use one job for each device. If one fails, the others don’t get the message again.

```bash
grail generate job domain PushAlert device_id:bigint title:string body:string path:string
```

Replace `Run` in `domain/push_alert_job.go`, and add `Sender *webpush.Sender` and `Services webpush.Providers` to the job’s fields.

```go
func (j PushAlertJob) Run(ctx context.Context, id int64, args PushAlertArgs) error {
	device, err := Devices.Find(ctx, j.DB, args.DeviceID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]string{"title": args.Title, "body": args.Body, "path": args.Path})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	err = j.Sender.Send(ctx, j.Services, webpush.Notification{
		Endpoint: device.Endpoint, P256dh: device.P256dh, Auth: device.Auth,
		Payload: payload, TTL: "3600",
	})
	if errors.Is(err, webpush.ErrExpired) {
		_, err = Devices.Destroy(ctx, j.DB, device.ID)
	}
	return err
}
```

`ErrExpired` is how you learn that somebody turned notifications off. Delete that one device and keep the person’s others. Other errors are worth another attempt, which the job gets by itself.

`TTL` says for how many seconds the push service keeps the message while the phone is off. An hour is enough for “your table is ready”. Without it, the limit is four weeks.

Create the sender in `queues`, in `cmd/worker/queues.go`, and give it to the job. Without a key, the worker doesn’t start.

```go
sender, err := webpush.New(os.Getenv("PUSH_PRIVATE_KEY"), "mailto:you@example.org")
if err != nil {
	return runtime, fmt.Errorf("PUSH_PRIVATE_KEY: %w", err)
}
runtime.Handlers = append(runtime.Handlers, domain.PushAlertJob{DB: db, Sender: sender, Services: domain.PushServices}.Handler())
```

The address is for the push services, in case your messages cause trouble.

To tell somebody, queue the job for each of their devices. Do that in the transaction that saves what the message is about.

```go
func PushToUser(ctx context.Context, tx record.Tx, userID int64, alert PushAlertArgs) error {
	devices, err := Devices.Where(Devices.UserID.Eq(userID)).All(ctx, tx)
	if err != nil {
		return err
	}
	var alerts []PushAlertArgs
	for _, device := range devices {
		alert.DeviceID = device.ID
		alerts = append(alerts, alert)
	}
	return PushAlertQueue.EnqueueAll(ctx, tx, alerts)
}
```

- **A notification isn’t a receipt.** When `Send` succeeds, the push service has taken the message. Nobody tells you whether it was seen, so keep anything important on a page or in an email too.
- **It can arrive twice**, if an answer gets lost. Write it so that this does no harm.
- **Keep it short and harmless.** It shows on a locked phone. The text can’t be longer than about 3,900 bytes.

## Test it {#test}

To see one on your own computer, turn notifications on, then queue a job for yourself. If nothing shows up, look at the browser’s and the system’s settings for notifications, and at the worker’s log.

In a test, replace the last step, so that nothing leaves your computer.

```go
func TestPushAlertJob(t *testing.T) {
	ctx, db := t.Context(), testapp.Records(t)
	_, private, err := webpush.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sender, err := webpush.New(private, "mailto:you@example.org")
	if err != nil {
		t.Fatal(err)
	}
	key, _, err := webpush.GenerateKey() // The browser makes a pair of its own.
	if err != nil {
		t.Fatal(err)
	}
	user, err := domain.CreateUser(ctx, db, "ada@example.org", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	device, err := domain.AddDevice(ctx, db, domain.Device{
		UserID: user.ID, Endpoint: "https://web.push.apple.com/ada", P256dh: key, Auth: "MDEyMzQ1Njc4OWFiY2RlZg",
	})
	if err != nil {
		t.Fatal(err)
	}
	var answer error
	services := domain.PushServices
	services.Resolver = publichttp.Transport{LookupNetIP: func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
	}}
	services.Transport = func(r *http.Request, _ netip.Addr) error { return errors.Join(r.Body.Close(), answer) }
	push := domain.PushAlertJob{DB: db, Sender: sender, Services: services}
	for _, step := range []struct {
		answer error
		left   int64
	}{{nil, 1}, {webpush.ErrExpired, 0}} {
		answer = step.answer
		if err := push.Run(ctx, 1, domain.PushAlertArgs{DeviceID: device.ID, Title: "Hello"}); err != nil {
			t.Fatal(err)
		}
		if n, err := domain.Devices.Count(ctx, db); err != nil || n != step.left {
			t.Fatalf("%d devices left, %v", n, err)
		}
	}
}
```
