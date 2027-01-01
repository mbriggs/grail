package load

import (
	"encoding/json/v2"
	"regexp"
	"strconv"
	"sync"
	"time"
)

var (
	// What the browser needs to change the right part of the page.
	priceSent = regexp.MustCompile(`^<turbo-stream action="update" target="price"><template><span data-price="(\d+)">`)
	listing   = regexp.MustCompile(`^<turbo-stream action="append" target="notices"><template><li id="notice_\d+" data-listed="([^"]+)" data-started="(\d+)">`)
)

// An update is on its way to some open pages.
type update struct {
	start time.Time
	left  map[int]bool
	count bool
}

// Updates checks that every open page gets the changes meant for it, and nothing else.
type Updates struct {
	Results
	waiting map[string]*update
	mu      sync.Mutex
}

// Left is how many updates haven't reached all their pages.
func (u *Updates) Left() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.waiting)
}

// Receive reads one message that page n got. Identifier names the page's subscription.
func (u *Updates) Receive(n int, identifier string, data []byte, confirmed chan error) {
	now := time.Now()
	var message struct {
		Type       string `json:"type"`
		Identifier string `json:"identifier"`
		Message    string `json:"message"`
	}
	if json.Unmarshal(data, &message) != nil {
		message.Type = "" // A ping carries a number.
	}
	switch message.Type {
	case "confirm_subscription":
		confirmed <- nil
	case "reject_subscription", "disconnect":
		u.Failed("the shop ended a subscription")
	}
	if message.Message != "" && message.Identifier != identifier {
		u.Failed("an update for another subscription")
	}
	if found := priceSent.FindStringSubmatch(message.Message); found != nil {
		u.seen(n, "price "+found[1], now, time.Time{})
	} else if found := listing.FindStringSubmatch(message.Message); found != nil {
		ns, err := strconv.ParseInt(found[2], 10, 64)
		if err != nil {
			u.Failed("a notice without a time")
		}
		u.seen(n, found[1], now, time.Unix(0, ns))
	} else if message.Type == "" && message.Message != "" {
		u.Failed("an update that the page can't show")
	}
}

// seen counts an update once the last page has it. The worker's updates start with their job.
func (u *Updates) seen(n int, key string, now, started time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	w := u.waiting[key]
	if w == nil || !w.left[n] {
		u.Failed("a page got an update twice, or one that wasn't for it")
		return
	}
	delete(w.left, n)
	if len(w.left) > 0 {
		return
	}
	delete(u.waiting, key)
	if !w.count {
		return
	}
	start := w.start
	if !started.IsZero() {
		u.Took("job started", started.Sub(w.start))
		start = started
	}
	u.Took("update seen by every page", now.Sub(start))
}

// Expect starts waiting for these pages to get an update.
func (u *Updates) Expect(key string, start time.Time, count bool, pages ...int) {
	left := map[int]bool{}
	for _, n := range pages {
		left[n] = true
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.waiting == nil {
		u.waiting = map[string]*update{}
	}
	u.waiting[key] = &update{start: start, left: left, count: count}
}
