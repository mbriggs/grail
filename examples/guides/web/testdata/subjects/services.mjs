import {method, pick, tools} from "./tools.mjs"

export function check(app,{chapter,run}) {
  const {sh,read,write,edit,migration}=tools(app,run)
  const code=pick(chapter("services",9))
  sh(code("generate model Order"))
  edit(migration("create_orders"),'"total_cents" INTEGER','"total_cents" INTEGER NOT NULL')
  edit(migration("create_notices"),'"event_id" TEXT','"event_id" TEXT NOT NULL')
  sh("grail db:migrate")
  write("internal/payments/payments.go",code("package payments")+"\n"+code("type Refusal"))
  sh(code("generate job domain ChargeOrder")+"grail generate job domain ConfirmPayment payment_id:string")
  const job="domain/charge_order_job.go"
  let text=read(job)
  text=text.replace(method(text,"ChargeOrderJob","Run"),code("j ChargeOrderJob) Run"))
  text=text.replace(/type ChargeOrderJob struct \{/,"$&\n\tPayments payments.Client")
  text=text.replace(/import \(/,'import (\n\t"errors"\n\t"example.com/blog/internal/payments"')
  write(job,text)
  text=read("cmd/worker/queues.go").replace("domain.ChargeOrderJob{DB: db}","domain.ChargeOrderJob{DB: db, Payments: payments.New(os.Getenv)}").replace("import (",'import (\n\t"example.com/blog/internal/payments"')
  write("cmd/worker/queues.go",text)
  write("domain/fetch.go",`package domain

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/mbriggs/grail/publichttp"
)

${code("func Fetch")}`)
  write("web/payment_notices.go",code("package web"))
  edit("web/routes.go",'	public.Handle("GET /cable"',"\t"+code('"POST /payments')+'	public.Handle("GET /cable"')
  write("domain/tries/services_test.go",`package tries

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/internal/payments"
	"example.com/blog/internal/testapp"
)

${code("func TestChargeOrderJob")}
func TestFetchRefusesThisMachine(t *testing.T) {
	service := httptest.NewServer(http.NotFoundHandler())
	defer service.Close()
	for _, address := range []string{service.URL, "http://169.254.169.254/"} {
		if _, err := domain.Fetch(t.Context(), address); err == nil {
			t.Fatal(address)
		}
	}
}
`)
  write("web/payment_notices_test.go",`package web_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"example.com/blog/domain"
	"example.com/blog/web"
)

func TestPaymentNotices(t *testing.T) {
	db := requestDB(t)
	t.Setenv("PAYMENTS_SECRET", "both know it")
	handler, err := web.Routes(db)
	if err != nil {
		t.Fatal(err)
	}
	const notice = \`{"id":"evt_1","payment_id":"pay_1"}\`
	mac := hmac.New(sha256.New, []byte("both know it"))
	mac.Write([]byte(notice))
	right := hex.EncodeToString(mac.Sum(nil))
	for _, c := range []struct {
		body, signature string
		want            int
	}{
		{notice, right, 204}, {notice, right, 204}, {notice + " ", right, 401}, {notice, "", 401}, {strings.Repeat("a", 65<<10), right, 400},
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://blog.example/payments/notices", strings.NewReader(c.body))
		r.Header.Set("X-Signature", c.signature)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%d, want %d", w.Code, c.want)
		}
	}
	stats, err := domain.ConfirmPaymentQueue.Stats(t.Context(), db)
	if err != nil || stats.Ready != 1 {
		t.Fatal(stats, err)
	}
}
`)
  sh("gofmt -w domain web cmd && go vet ./... && grail lint")
  sh("go test -count=1 -v ./domain/tries ./web -run 'TestChargeOrderJob|TestFetchRef|TestPaymentNotices'")
}
