package controllers

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/mbriggs/grail/examples/campfire/accounts"
)

func TestValidationMessage(t *testing.T) {
	wrapped := fmt.Errorf("private detail: %w", accounts.ErrAccountName)
	message, ok := ValidationMessage(wrapped, accounts.ErrBot, accounts.ErrAccountName)
	if !ok || message != accounts.ErrAccountName.Error() {
		t.Fatal(message, ok)
	}
	for _, err := range []error{nil, accounts.ErrLogo, errors.Join(wrapped, errors.New("rollback"))} {
		if msg, shown := ValidationMessage(err, accounts.ErrAccountName); shown || msg != "" {
			t.Fatal(err, msg)
		}
	}
	joined := errors.Join(accounts.ErrForbidden, errors.New("rollback"))
	if page, err := PermissionResult(nil, joined); page != nil || !errors.Is(err, joined) {
		t.Fatal("lost rollback failure", err)
	}
}

func TestInvalidInput(t *testing.T) {
	for _, cause := range []error{nil, errors.New("bad field")} {
		page, err := InvalidInput(cause)
		if err != nil || page == nil {
			t.Fatal("expected a client error response", err)
		}
		res := httptest.NewRecorder()
		if sendErr := page(res); sendErr != nil || res.Code != http.StatusBadRequest || res.Body.Len() != 0 {
			t.Fatal(sendErr, res.Code, res.Body.String())
		}
	}
	joined := errors.Join(errors.New("bad field"), errors.New("cleanup failed"))
	if page, err := InvalidInput(joined); page != nil || !errors.Is(err, joined) {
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
