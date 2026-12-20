package opengraph

import (
	"bytes"
	"testing"
)

func FuzzDocument(f *testing.F) {
	f.Fuzz(func(t *testing.T, s string) {
		b := []byte(s)
		p := document(b)
		if !bytes.Equal(b, []byte(s)) || document([]byte(s)) != p {
			t.Fatal("preview changed on replay")
		}
	})
}
