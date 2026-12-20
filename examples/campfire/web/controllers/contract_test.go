package controllers

import (
	"database/sql"
	"errors"
	"net/url"
	"testing"
)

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
