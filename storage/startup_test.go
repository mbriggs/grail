package storage

import (
	"errors"
	"io/fs"
	"net/http"
	"testing"
)

func TestStorageStartup(t *testing.T) {
	if !errors.Is((Disk{}).Check(), fs.ErrInvalid) || !errors.Is((Bucket{}).Check(), fs.ErrInvalid) {
		t.Fatal("accepted incomplete storage")
	}
	b := Bucket{URL: "https://store.example", Transport: http.DefaultTransport, Limit: 1024}
	if err := b.Check(); err != nil {
		t.Fatal(err)
	}
}
