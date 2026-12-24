package controllers

import (
	"context"
	"errors"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/mbriggs/grail/examples/store/inventory"
	"github.com/mbriggs/grail/record"
	"github.com/mbriggs/grail/web"
	"github.com/mbriggs/grail/web/webtest"
)

type failingDB struct {
	record.DB
	err error
}

func (db failingDB) Transaction(context.Context, func(record.Tx) error) error { return db.err }

// A restock sends the reader back to the product. A restock whose rollback
// also failed is a server error.
func TestSubscribeRollbackFailure(t *testing.T) {
	t.Parallel()
	notices, err := web.NewFlashStore[string]("store_flash", time.Minute, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		err  error
		code int
	}{
		{nil, 303},
		{inventory.ErrStale, 303},
		{errors.Join(inventory.ErrStale, errors.New("rollback failed")), 500},
	} {
		c := SubscribersController{New(failingDB{err: test.err}, notices, "/products", webtest.Files(t), "")}
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/products/1/subscribers", nil)
		r.PostForm = url.Values{"subscriber[email]": {"ada@example.org"}}
		r.SetPathValue("id", "1")
		w := httptest.NewRecorder()
		c.Actions().Create(w, r)
		if w.Code != test.code {
			t.Errorf("%v: %d", test.err, w.Code)
		}
	}
}
