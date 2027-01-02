// Command client is everyone who uses the shop during the load test: 100 requests a second
// from 200 people, each with a page open that shows live changes. A request starts on time
// even if earlier ones are slow, and its time counts from when it was due.
package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/mbriggs/grail/tools/verify/load"
)

const (
	base     = "http://127.0.0.1:3000"
	people   = 200
	sellers  = 40 // The last ones wait for news about products they add.
	watched  = 40 // Products with an open page. Everyone else looks at one of these.
	products = 10_000
	rate     = 100
	warmUp   = time.Minute
	drain    = 30 * time.Second
	password = "a password for the load test"
)

var shop = &http.Client{
	Timeout:       30 * time.Second,
	Transport:     &http.Transport{MaxIdleConnsPerHost: people, MaxIdleConns: people},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type person struct {
	cookies map[string]string
	token   string
	address string
	email   string
}

type clients struct {
	load.Updates
	people []*person
	mu     sync.Mutex
	visits int
	stock  [products + 1]struct {
		version, price int
		busy           bool
	}
}

func main() {
	duration := flag.Duration("for", 5*time.Minute, "how long to measure")
	flag.Parse()
	missed, err := run(context.Background(), *duration)
	if err != nil {
		fmt.Println(err)
	}
	if err != nil || missed > 0 {
		os.Exit(1)
	}
}

func run(ctx context.Context, duration time.Duration) (int, error) {
	if err := ready(ctx); err != nil {
		return 0, err
	}
	l := &clients{}
	for n := range people {
		p := &person{address: fmt.Sprintf("10.0.%d.%d", n/100, n%100+1), email: fmt.Sprintf("person%d@example.org", n)}
		if err := p.prepare(ctx); err != nil {
			return 0, err
		}
		if err := p.signIn(ctx); err != nil {
			return 0, err
		}
		if err := p.findToken(ctx, "/products/new"); err != nil {
			return 0, err
		}
		l.people = append(l.people, p)
	}
	for n, p := range l.people {
		if err := l.watch(ctx, n, p); err != nil {
			return 0, fmt.Errorf("page %d: %w", n, err)
		}
	}
	l.serve(ctx, duration)
	l.reread(ctx)
	return l.Report(os.Stdout)
}

func ready(ctx context.Context) error {
	for range 600 {
		if response, err := (&person{address: "10.1.0.1"}).send(ctx, http.MethodGet, "/ready", nil); err == nil && response.status == http.StatusOK {
			return nil
		}
		time.Sleep(time.Second)
	}
	return errors.New("the shop didn't start within 10 minutes")
}

type answer struct {
	body     string
	location string
	cookies  []*http.Cookie
	status   int
}

// send is the HTTPS proxy in front of the shop as well as the browser behind it.
func (p *person) send(ctx context.Context, method, path string, form url.Values) (answer, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	request, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return answer{}, err
	}
	request.Host, request.Header = "shop.example", p.headers()
	if form != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	response, err := shop.Do(request)
	if err != nil {
		return answer{}, err
	}
	data, err := io.ReadAll(response.Body)
	return answer{string(data), response.Header.Get("Location"), response.Cookies(), response.StatusCode}, errors.Join(err, response.Body.Close())
}

func (p *person) headers() http.Header {
	h := http.Header{"X-Forwarded-For": {p.address}, "X-Forwarded-Proto": {"https"}, "Origin": {"https://shop.example"}, "Sec-Fetch-Site": {"same-origin"}, "Accept": {"text/html"}}
	var cookies []string
	for name, value := range p.cookies {
		cookies = append(cookies, name+"="+value)
	}
	if len(cookies) > 0 {
		h.Set("Cookie", strings.Join(cookies, "; "))
	}
	return h
}

var tokenField = regexp.MustCompile(`name="authenticity_token"[^>]*value="([^"]+)"|value="([^"]+)"[^>]*name="authenticity_token"`)

func (p *person) findToken(ctx context.Context, path string) error {
	page, err := p.send(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	found := tokenField.FindStringSubmatch(page.body)
	if page.status != http.StatusOK || found == nil {
		return fmt.Errorf("no form on %s: %d %.300s", path, page.status, page.body)
	}
	p.token = found[1] + found[2]
	p.keep(page.cookies)
	return nil
}

func (p *person) keep(cookies []*http.Cookie) {
	if p.cookies == nil {
		p.cookies = map[string]string{}
	}
	for _, c := range cookies {
		if c.MaxAge < 0 {
			delete(p.cookies, c.Name)
		} else {
			p.cookies[c.Name] = c.Value
		}
	}
}

func (p *person) prepare(ctx context.Context) error { return p.findToken(ctx, "/session/new") }

func (p *person) signIn(ctx context.Context) error {
	got, err := p.send(ctx, http.MethodPost, "/session", url.Values{"authenticity_token": {p.token}, "email_address": {p.email}, "password": {password}})
	if err != nil {
		return err
	}
	if got.status != http.StatusSeeOther || got.location != "/session" {
		return fmt.Errorf("signing in got %d, %q", got.status, got.location)
	}
	p.keep(got.cookies)
	return nil
}

var (
	streamName = regexp.MustCompile(`signed-stream-name="([^"]+)"`)
	priceShown = regexp.MustCompile(`data-price="(\d+)"`)
)

// watch opens the page that this person leaves open.
func (l *clients) watch(ctx context.Context, n int, p *person) error {
	path := "/products"
	if n < people-sellers {
		path = fmt.Sprintf("/products/%d", n%watched+1)
	}
	page, err := p.send(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	name := streamName.FindStringSubmatch(page.body)
	if name == nil {
		return fmt.Errorf("no stream on %s: %d %.300s", path, page.status, page.body)
	}
	connection, _, err := websocket.Dial(ctx, strings.Replace(base, "http", "ws", 1)+"/cable", &websocket.DialOptions{ //nolint:bodyclose // The library closes it.
		Host: "shop.example", HTTPHeader: p.headers(), Subprotocols: []string{"actioncable-v1-json"}, HTTPClient: &http.Client{Timeout: 30 * time.Second}, // To connect.
	})
	if err != nil {
		return err
	}
	identifier, err := json.Marshal(struct {
		Channel string `json:"channel"`
		Name    string `json:"signed_stream_name"`
	}{"Turbo::StreamsChannel", name[1]})
	if err != nil {
		return err
	}
	command, err := json.Marshal(map[string]string{"command": "subscribe", "identifier": string(identifier)})
	if err != nil {
		return err
	}
	if err := connection.Write(ctx, websocket.MessageText, command); err != nil {
		return err
	}
	confirmed := make(chan error, 1)
	go func() {
		for {
			_, data, err := connection.Read(ctx)
			if err != nil {
				l.Failed("an open page lost its connection: " + err.Error())
				confirmed <- err
				return
			}
			l.Receive(n, string(identifier), data, confirmed)
		}
	}()
	select {
	case err := <-confirmed:
		return err
	case <-time.After(10 * time.Second):
		return errors.New("the subscription wasn't confirmed")
	}
}

type request struct {
	do     func(context.Context) error
	before func(context.Context) error
	name   string
}

// serve sends the same requests at the same moments in every run.
func (l *clients) serve(ctx context.Context, duration time.Duration) {
	random := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // A repeatable schedule.
	begin := time.Now().Add(5 * time.Second)
	var running sync.WaitGroup
	sampling, stop := context.WithCancel(ctx)
	go l.sample(sampling, begin.Add(warmUp), begin.Add(warmUp+duration))
	due := time.Duration(0)
	for n := 0; due < warmUp+duration; n++ {
		count := due >= warmUp
		start := begin.Add(due)
		r := l.choose(random, n, start, count)
		if r.before != nil {
			running.Go(func() {
				time.Sleep(time.Until(start.Add(-2 * time.Second)))
				began := time.Now()
				if err := r.before(ctx); err != nil {
					l.Failed("preparing: " + err.Error())
					return
				}
				if count {
					l.Took("sign-in page", time.Since(began))
				}
				l.perform(ctx, r, start, count)
			})
		} else {
			time.Sleep(time.Until(start.Add(-3 * time.Second))) // Choosing needs to know which edits are done.
			running.Go(func() { l.perform(ctx, r, start, count) })
		}
		due += time.Duration(random.ExpFloat64() * float64(time.Second) / rate)
	}
	running.Wait()
	stop()
	for end := time.Now().Add(drain); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if l.Left() == 0 {
			return
		}
	}
	for range l.Left() {
		l.Failed("an update never reached every page")
	}
}

func (l *clients) perform(ctx context.Context, r request, start time.Time, count bool) {
	time.Sleep(time.Until(start))
	if time.Since(start) > 50*time.Millisecond {
		// Times count from when a request was due, so this never flatters the shop. The
		// second tells what else happened then, here or in the server's log.
		l.Failed("the client itself was late at " + time.Now().UTC().Format(time.TimeOnly))
	}
	err := r.do(ctx)
	if err != nil {
		l.Failed(r.name + ": " + err.Error())
	}
	if count {
		l.Took(r.name, time.Since(start))
	}
}

func (l *clients) choose(random *rand.Rand, n int, start time.Time, count bool) request {
	p := l.people[random.IntN(people)]
	switch share := random.IntN(100); {
	case share < 38:
		return request{name: "list", do: func(ctx context.Context) error {
			got, err := p.send(ctx, http.MethodGet, "/products", nil)
			return expectPage(got, err, strings.Count(got.body, `href="/products/`) >= 50)
		}}
	case share < 76:
		id := random.IntN(products) + 1
		return request{name: "record", do: func(ctx context.Context) error {
			got, err := p.send(ctx, http.MethodGet, fmt.Sprintf("/products/%d", id), nil)
			return expectPage(got, err, strings.Contains(got.body, fmt.Sprintf("Product %d</dd>", id)) && priceShown.MatchString(got.body))
		}}
	case share < 91:
		return l.edit(random, n, p, start, count)
	case share < 96:
		seller := people - sellers + random.IntN(sellers)
		return request{name: "create", do: func(ctx context.Context) error {
			p, name := l.people[seller], fmt.Sprintf("New product %d", n) //nolint:govet // The seller adds it.
			l.Expect(name, start, count, seller)
			got, err := p.send(ctx, http.MethodPost, "/products", url.Values{"authenticity_token": {p.token}, "product[name]": {name}, "product[price]": {"1"}, "product[stock]": {"1"}, "product[listed]": {"0"}})
			return expectRedirect(got, err, "/products/")
		}}
	case share < 98:
		who := l.people[l.visits%people] // In turn, to stay below the limits for one person.
		l.visits++
		visitor := &person{address: who.address, email: who.email}
		return request{name: "sign-in", before: visitor.prepare, do: visitor.signIn}
	default:
		return request{name: "report", do: func(ctx context.Context) error {
			got, err := p.send(ctx, http.MethodGet, "/report", nil)
			return expectPage(got, err, strings.HasSuffix(got.body, " products"))
		}}
	}
}

// edit changes a product that nobody else is changing. Half of the edits are to products that
// other people have open.
func (l *clients) edit(random *rand.Rand, n int, p *person, start time.Time, count bool) request {
	id := random.IntN(products) + 1
	if random.IntN(2) == 0 {
		id = random.IntN(watched) + 1
	}
	return request{name: "edit", do: func(ctx context.Context) error {
		l.mu.Lock()
		for l.stock[id].busy {
			id = id%products + 1
		}
		l.stock[id].busy = true
		version := l.stock[id].version
		l.mu.Unlock()
		price := 1000 + n
		if id <= watched {
			var pages []int
			for page := id - 1; page < people-sellers; page += watched {
				pages = append(pages, page)
			}
			l.Expect(fmt.Sprintf("price %d", price), start, count, pages...)
		}
		got, err := p.send(ctx, http.MethodPost, fmt.Sprintf("/products/%d", id), url.Values{"_method": {"PATCH"}, "authenticity_token": {p.token}, "version": {strconv.Itoa(version)},
			"product[name]": {fmt.Sprintf("Product %d", id)}, "product[price]": {strconv.Itoa(price)}, "product[stock]": {"1"}, "product[listed]": {"0", "1"}})
		err = expectRedirect(got, err, fmt.Sprintf("/products/%d", id))
		l.mu.Lock()
		defer l.mu.Unlock()
		if err == nil {
			l.stock[id].version, l.stock[id].price = version+1, price
		}
		l.stock[id].busy = false
		return err
	}}
}

func expectPage(got answer, err error, right bool) error {
	if err != nil {
		return err
	}
	if got.status != http.StatusOK || !right {
		return fmt.Errorf("got %d and another page", got.status)
	}
	return nil
}

func expectRedirect(got answer, err error, to string) error {
	if err != nil {
		return err
	}
	if got.status != http.StatusSeeOther || !strings.HasPrefix(got.location, to) {
		return fmt.Errorf("got %d, %q and %q", got.status, got.location, refusal.FindAllString(got.body, 3))
	}
	return nil
}

var refusal = regexp.MustCompile(`(?s)<[^>]*(?:role="alert"|class="error)[^>]*>.{0,200}`)

// reread checks that the last edit of each product is what the shop shows.
func (l *clients) reread(ctx context.Context) {
	checked := 0
	for id := 1; id <= products; id++ {
		if l.stock[id].version == 0 {
			continue
		}
		checked++
		got, err := l.people[0].send(ctx, http.MethodGet, fmt.Sprintf("/products/%d", id), nil)
		if err != nil || !strings.Contains(got.body, fmt.Sprintf(`data-price="%d"`, l.stock[id].price)) {
			l.Failed("an edit was lost")
		}
	}
	if checked == 0 {
		l.Failed("nothing was edited")
	}
}

// sample reads both processes' memory, and the size of SQLite's write-ahead log.
func (l *clients) sample(ctx context.Context, begin, end time.Time) {
	time.Sleep(time.Until(begin))
	for time.Now().Before(end) && ctx.Err() == nil {
		wal := int64(-1)
		if info, err := os.Stat("/cache/shop.sqlite3-wal"); err == nil {
			wal = info.Size()
		} else if _, err := os.Stat("/cache/shop.sqlite3"); err == nil {
			l.Failed("SQLite's log can't be measured")
		}
		web := resident("web")
		if web == 0 {
			l.Failed("the web server's memory can't be measured")
		}
		l.Sizes(web, resident("worker"), wal)
		time.Sleep(5 * time.Second)
	}
}

func resident(name string) int64 {
	paths, err := filepath.Glob("/proc/[0-9]*/status")
	if err != nil {
		return 0
	}
	for _, path := range paths {
		data, err := os.ReadFile(path) //nolint:gosec // Linux's own files.
		if err != nil || !strings.HasPrefix(string(data), "Name:\t"+name+"\n") {
			continue
		}
		_, rest, _ := strings.Cut(string(data), "VmRSS:")
		var kilobytes int64
		if _, err := fmt.Sscan(rest, &kilobytes); err == nil {
			return kilobytes << 10
		}
	}
	return 0
}
