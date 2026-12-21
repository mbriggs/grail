package controllers

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"testing/fstest"

	"github.com/mbriggs/grail/examples/campfire/accounts"
	"github.com/mbriggs/grail/web"
)

func TestValidationMessage(t *testing.T) {
	wrapped := fmt.Errorf("private detail: %w", accounts.ErrAccountName)
	message, ok := web.ValidationMessage(wrapped, accounts.ErrBot, accounts.ErrAccountName)
	if !ok || message != accounts.ErrAccountName.Error() {
		t.Fatal(message, ok)
	}
	for _, err := range []error{nil, accounts.ErrLogo, errors.Join(wrapped, errors.New("rollback"))} {
		if msg, shown := web.ValidationMessage(err, accounts.ErrAccountName); shown || msg != "" {
			t.Fatal(err, msg)
		}
	}
	joined := errors.Join(accounts.ErrForbidden, errors.New("rollback"))
	if page, err := PermissionResult(nil, joined); page != nil || !errors.Is(err, joined) {
		t.Fatal("lost rollback failure", err)
	}
	if status := AccountStatus(errors.Join(accounts.ErrUnauthorized, joined)); status != 500 {
		t.Fatal("classified failed authentication cleanup", status)
	}
	if path, err := RoomPath(0, fmt.Errorf("no memberships: %w", sql.ErrNoRows)); path != "/" || err != nil {
		t.Fatal(path, err)
	}
	missing := errors.Join(sql.ErrNoRows, joined)
	if path, err := RoomPath(0, missing); path != "" || !errors.Is(err, missing) {
		t.Fatal("dropped missing room cleanup failure", path, err)
	}
}

func TestInvalidInput(t *testing.T) {
	for _, cause := range []error{nil, errors.New("bad field")} {
		page, err := web.InvalidInput(cause)
		if err != nil || page == nil {
			t.Fatal("expected a client error response", err)
		}
		res := httptest.NewRecorder()
		if sendErr := page(res); sendErr != nil || res.Code != http.StatusBadRequest || res.Body.Len() != 0 {
			t.Fatal(sendErr, res.Code, res.Body.String())
		}
	}
	joined := errors.Join(errors.New("bad field"), errors.New("cleanup failed"))
	if page, err := web.InvalidInput(joined); page != nil || !errors.Is(err, joined) {
		t.Fatal("lost cleanup error", err)
	}
}

func TestPageBounds(t *testing.T) {
	if n, err := PageNumber(nil); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	for _, v := range [][]string{{"0"}, {"1", "2"}, {"2147483648"}} {
		if _, err := PageNumber(url.Values{"page": v}); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(v, err)
		}
	}
}

func TestTurboError(t *testing.T) {
	const entry web.View[struct{}, string] = "messages/error"
	set, err := web.LoadViews(fstest.MapFS{"messages/error.html.grail": {Data: []byte("<template>{{ data }}</template>")}}, entry)
	if err != nil {
		t.Fatal(err)
	}
	if response, renderErr := TurboError(nil, entry, "private", 422); renderErr == nil || response != nil {
		t.Fatal("returned a stream after a failed render", renderErr)
	}
	response, err := TurboError(set.Snapshot(), entry, "<invalid>", 422)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if sendErr := response(w); sendErr != nil || w.Code != 422 || w.Header().Get("Content-Type") != web.TurboStream+"; charset=utf-8" || w.Body.String() != "<template>&lt;invalid&gt;</template>" {
		t.Fatal(w, sendErr)
	}
}
