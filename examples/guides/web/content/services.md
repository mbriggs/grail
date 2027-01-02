# Call other services

Send requests to another server, and take the ones it sends you.

The examples charge orders through a payment service. Most services offer a Go package. Use it if there’s a good one, and the rest of this page still applies.

```bash
grail generate model Order total_cents:integer payment_id:string
grail generate model Notice event_id:string:uniq
```

The new columns may be empty. That’s right for `payment_id`, since an order has no payment at first. Write `NOT NULL` after `total_cents` and `event_id` in the two migrations, and run `grail db:migrate`.

## Put the calls in one place {#client}

Give the service a type of its own, so that the rest of your code doesn’t deal with HTTP. Save this as `internal/payments/payments.go`.

```go
package payments

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

type Client struct {
	URL, Key string
	HTTP     *http.Client
}

func New(getenv func(string) string) Client {
	return Client{
		URL: getenv("PAYMENTS_URL"), Key: getenv("PAYMENTS_KEY"),
		HTTP: &http.Client{Timeout: 10 * time.Second},
	}
}

type Charge struct {
	OrderID int64 `json:"order_id"`
	Cents   int64 `json:"cents"`
}

// Create charges an order and returns the payment's ID.
func (c Client) Create(ctx context.Context, charge Charge) (string, error) {
	body, err := json.Marshal(charge)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.URL+"/charges", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.Key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", fmt.Sprintf("order-%d", charge.OrderID))
	res, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusCreated {
		return "", refused(res)
	}
	var payment struct {
		ID string `json:"id"`
	}
	if err := json.UnmarshalRead(io.LimitReader(res.Body, 1<<20), &payment); err != nil {
		return "", err
	}
	if payment.ID == "" {
		return "", errors.New("payments: the answer has no ID")
	}
	return payment.ID, nil
}
```

- **Always set a timeout.** Go’s own `http.DefaultClient` waits forever, and so would your job.
- **Check the status.** Go only returns an error if no answer came. A refusal is an answer.
- **Look at what you got.** A page that says “Sign in” also arrives with a 200.
- **Limit what you read.** A broken server can send without end.
- **Keep the key out of the code and the log.** Read it from the environment, like your [other secrets](/guides/production#secrets).

## Tell refusals apart {#refusals}

Some problems go away if you wait, and others don’t. Say which one it is. This goes in the same file.

```go
// Refusal is an answer other than the one we hoped for.
type Refusal struct {
	Status int
	Until  time.Time // when to come back, if the service said so
}

func (r Refusal) Error() string { return fmt.Sprintf("payments: status %d", r.Status) }

func refused(res *http.Response) error {
	r := Refusal{Status: res.StatusCode}
	if seconds, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && seconds >= 0 {
		r.Until = time.Now().Add(time.Duration(min(seconds, 3600)) * time.Second)
	}
	return r
}
```

`Retry-After` can also hold a date. [http.ParseTime](https://pkg.go.dev/net/http#ParseTime) reads it, if your service does that.

## Call it from a job {#job}

Somebody else’s server can be slow or away. In a [job](/guides/jobs), nobody waits for it, and a failed call is made again.

```bash
grail generate job domain ChargeOrder order_id:bigint
```

Add `Payments payments.Client` to the job’s fields, set it in `cmd/worker/queues.go` with `payments.New(os.Getenv)`, and replace `Run`.

```go
func (j ChargeOrderJob) Run(ctx context.Context, id int64, args ChargeOrderArgs) error {
	order, err := Orders.Find(ctx, j.DB, args.OrderID)
	if err != nil {
		return err
	}
	if order.PaymentID != nil {
		return nil // An earlier attempt got this far.
	}
	paymentID, err := j.Payments.Create(ctx, payments.Charge{OrderID: order.ID, Cents: order.TotalCents})
	if refusal, ok := errors.AsType[payments.Refusal](err); ok && !refusal.Until.IsZero() {
		return job.WaitUntil(refusal.Until, err)
	}
	if err != nil {
		return err
	}
	_, err = Orders.Update(ctx, j.DB, order.ID, Orders.PaymentID.Set(paymentID))
	return err
}
```

Queue it in the transaction that saves the order, and don’t make the call inside a transaction. It would hold up the database for as long as the other server takes.

If the connection breaks, you don’t know whether the charge went through. The `Idempotency-Key` solves that. The service recognizes the second request by it and doesn’t charge again. If your service has nothing like it, use [job.Once](/guides/jobs#twice), which makes a call at most once.

If the service allows only so many calls, [set a rate](https://github.com/mbriggs/grail/blob/main/job/README.md#rate-limits) for all your workers together.

## Fetch an address that somebody typed {#addresses}

Visitors can give you an address too, such as a picture to copy or a feed to read. Then the danger is the address itself. `http://localhost:8080` or `http://169.254.169.254` reaches servers that only your machine can see.

```go
func Fetch(ctx context.Context, address string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return nil, err
	}
	client := publichttp.Options{Timeout: 10 * time.Second, MaxBytes: 1 << 20}.Client()
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered with status %d", req.URL.Host, res.StatusCode)
	}
	return io.ReadAll(res.Body)
}
```

[publichttp](https://pkg.go.dev/github.com/mbriggs/grail/publichttp) only connects to public addresses, checks each redirect as well, and fails when there’s more than `MaxBytes`. Set `MaxRedirects: -1` to follow none. The file is still a stranger’s, so check what’s in it before you use it, and finish the download before you open a transaction.

## Receive a webhook {#webhooks}

A webhook is a request that the other service sends you, for example when a payment has arrived. Anyone can send one to that address, so the service signs it with a secret that you both know. Save this as `web/payment_notices.go`.

```go
package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"io"
	"net/http"

	"example.com/blog/domain"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
)

type paymentNotices struct {
	db     record.DB
	secret string
}

func (p paymentNotices) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		http.Error(w, "too large or incomplete", http.StatusBadRequest)
		return
	}
	mac := hmac.New(sha256.New, []byte(p.secret))
	mac.Write(body)
	signature, err := hex.DecodeString(r.Header.Get("X-Signature"))
	if p.secret == "" || err != nil || !hmac.Equal(signature, mac.Sum(nil)) {
		http.Error(w, "wrong signature", http.StatusUnauthorized)
		return
	}
	var notice struct {
		ID        string `json:"id"`
		PaymentID string `json:"payment_id"`
	}
	if err := json.Unmarshal(body, &notice); err != nil || notice.ID == "" {
		http.Error(w, "not a notice", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	err = p.db.Transaction(ctx, func(tx record.Tx) error {
		same := domain.Notices.Where(domain.Notices.EventID.Eq(notice.ID))
		_, fresh, err := domain.Notices.FindOrCreate(ctx, tx, record.Lookup[domain.Notice]{Match: same})
		if err != nil || !fresh {
			return err
		}
		return domain.ConfirmPaymentQueue.Enqueue(ctx, tx, domain.ConfirmPaymentArgs{PaymentID: notice.PaymentID})
	})
	if err != nil {
		web.Failure(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
```

Add it to the public routes in `web/routes.go`. Forms are protected by a token that only your pages have, so a webhook can’t go with them.

```go
public.Handle("POST /payments/notices", paymentNotices{db: db, secret: os.Getenv("PAYMENTS_SECRET")})
```

- **Compare the signature with the exact bytes.** Check it before you read the JSON. Your service’s documentation says what it signs and in which header. Many sign the time as well. Then refuse what’s older than a few minutes.
- **Expect each notice more than once.** A service that gets no answer sends it again. The unique `event_id` keeps the second one from doing anything.
- **Answer fast.** Save the notice, queue a job for the work, and say 204. Any error makes the service try again later.
- **Don’t rely on the order.** “Paid” can arrive before “created”. Let the job ask the service for the current state.

To try it on your own computer, the service needs a way in. Most have a command that passes notices on to `localhost`.

## Test it {#test}

Put a small server in the place of the real one. It can refuse too, which the real one seldom does when you need it.

```go
func TestChargeOrderJob(t *testing.T) {
	ctx, db := t.Context(), testapp.Records(t)
	answers := []int{http.StatusServiceUnavailable, http.StatusCreated}
	var keys []string
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		w.WriteHeader(answers[len(keys)-1])
		_, _ = w.Write([]byte(`{"id":"pay_1"}`))
	}))
	defer service.Close()
	order, err := domain.Orders.Create(ctx, db, domain.Orders.TotalCents.Set(1200))
	if err != nil {
		t.Fatal(err)
	}
	charge := domain.ChargeOrderJob{DB: db, Payments: payments.Client{URL: service.URL, HTTP: service.Client()}}
	args := domain.ChargeOrderArgs{OrderID: order.ID}
	if err := charge.Run(ctx, 1, args); err == nil {
		t.Fatal("the refused charge passed")
	}
	// The third run finds the payment and makes no call.
	for range 2 {
		if err := charge.Run(ctx, 1, args); err != nil {
			t.Fatal(err)
		}
	}
	order, err = domain.Orders.Find(ctx, db, order.ID)
	if err != nil || order.PaymentID == nil || *order.PaymentID != "pay_1" {
		t.Fatal(order, err)
	}
	if len(keys) != 2 || keys[0] != keys[1] {
		t.Fatal(keys)
	}
}
```

Test the webhook through `web.Routes`, as in [Testing](/guides/testing). Send it a right signature, a wrong one, and the same notice twice.
