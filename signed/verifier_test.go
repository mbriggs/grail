package signed

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
)

// Generated with ../rails/activesupport, digest SHA256, serializer JSON,
// and both settings of use_message_serializer_for_metadata.
func TestRails(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	plain, err := New[string]("", key)
	if err != nil {
		t.Fatal(err)
	}
	scoped, err := New[string]("stream", key)
	if err != nil {
		t.Fatal(err)
	}
	const turbo = "InJvb21zIg==--178f69c7261e2762db99546300583d93b518e6ae8808bd64cff4d2ff5866c2b4"
	const modern = "eyJfcmFpbHMiOnsiZGF0YSI6InJvb21zIiwiZXhwIjoiMjA5OS0wMS0wMVQwMDowMDowMC4wMDBaIiwicHVyIjoic3RyZWFtIn19--5824082be2b35eab6ad826f3b853e7517de240fcf526c6e2aa9a765665feec0a"
	const nested = "eyJfcmFpbHMiOnsibWVzc2FnZSI6IkluSnZiMjF6SWc9PSIsImV4cCI6IjIwOTktMDEtMDFUMDA6MDA6MDAuMDAwWiIsInB1ciI6InN0cmVhbSJ9fQ==--0eeb79db14343853bdd352691f62b13cd7661c6f6f99b38e66daacd284c7fd39"
	expiry := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	if got, err := plain.Sign("rooms", time.Time{}); err != nil || got != turbo {
		t.Fatal(got, err)
	}
	if got, err := scoped.Sign("rooms", expiry); err != nil || got != modern {
		t.Fatal(got, err)
	}
	if _, err := scoped.Verify(turbo); !errtree.Exact(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := scoped.verify(nested, expiry.Add(-time.Millisecond)); !errtree.Exact(err, ErrInvalid) {
		t.Fatal("accepted nested metadata", err)
	}

	if got, _, err := scoped.verify(modern, expiry.Add(-time.Millisecond)); err != nil || got != "rooms" {
		t.Fatal(got, err)
	}
	if _, _, err := scoped.verify(modern, expiry); !errtree.Exact(err, ErrInvalid) {
		t.Fatal("not expired", err)
	}
	if _, err := plain.Verify(modern); !errtree.Exact(err, ErrInvalid) {
		t.Fatal("purpose ignored", err)
	}
}

func TestRotation(t *testing.T) {
	first, second := bytes.Repeat([]byte{7}, 32), bytes.Repeat([]byte{8}, 32)
	for _, keys := range [][][]byte{nil, {first[:31]}, {first, first}} {
		if _, err := New[int]("test", keys...); !errtree.Exact(err, ErrKey) {
			t.Fatal(err)
		}
	}
	old, _ := New[string]("invite", first)
	both, _ := New[string]("invite", first, second)
	next, _ := New[string]("invite", second)
	wrong, _ := New[string]("login", first, second)
	clear(first)
	clear(second)
	const text = "🌿/+=? 旅"
	before, err := old.SignURL(text, time.Time{})
	if err != nil || strings.ContainsAny(before, "+/=") {
		t.Fatal(before, err)
	}
	after, err := both.SignURL(text, time.Time{})
	if err != nil || after == before {
		t.Fatal(after, err)
	}
	if got, err := both.Verify(before); err != nil || got != text {
		t.Fatal(got, err)
	}
	if got, err := next.Verify(after); err != nil || got != text {
		t.Fatal(got, err)
	}
	if _, err := wrong.Verify(after); !errtree.Exact(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := next.Verify(before); !errtree.Exact(err, ErrInvalid) {
		t.Fatal(err)
	}
	if strings.Contains(fmt.Sprintf("%#v %v", both, *both), "0x7") {
		t.Fatal("keys disclosed")
	}
	for _, bad := range []string{"", "--", before[1:], after + "0", "!" + after[1:], after[:len(after)-1] + "!"} {
		if _, err := both.Verify(bad); !errtree.Exact(err, ErrInvalid) {
			t.Fatal(bad, err)
		}
	}
}

func TestReservedMetadata(t *testing.T) {
	key := bytes.Repeat([]byte{1}, 32)
	v, _ := New[any]("", key)
	if _, err := v.Sign(map[string]any{"_rails": map[string]any{"pur": "invite", "data": "admin"}}, time.Time{}); err == nil {
		t.Fatal("metadata injection")
	}
	var empty Verifier[string]
	if _, err := empty.Sign("x", time.Time{}); !errtree.Exact(err, ErrKey) {
		t.Fatal(err)
	}
}

// Sign arbitrary JSON inside the harness so mutations reach metadata checks.
// Leading JSON whitespace cannot remove a purpose or revive expired data.
func FuzzAuthenticatedEnvelope(f *testing.F) {
	f.Add(`{"_rails":{"data":"private","pur":"invite"}}`)
	f.Add(`{"_rails":{"data":"expired","exp":"2000-01-01T00:00:00Z"}}`)
	f.Add(`{"value":1}`)
	v, err := New[json.RawMessage]("", bytes.Repeat([]byte{1}, 32))
	if err != nil {
		f.Fatal(err)
	}
	now := time.Unix(1700000000, 0)
	verify := func(raw string) (json.RawMessage, bool) {
		body := base64.StdEncoding.EncodeToString([]byte(raw))
		data, _, err := v.verify(body+"--"+v.keys[0].digest(body), now)
		return data, err == nil
	}
	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 64<<10 {
			return
		}
		a, ok := verify(raw)
		b, also := verify(" \r\n\t" + raw)
		if ok != also || !bytes.Equal(a, b) {
			t.Fatalf("whitespace changed authenticated result: %v vs %v", ok, also)
		}
	})
}

func FuzzVerify(f *testing.F) {
	key := bytes.Repeat([]byte{42}, 32)
	v, err := New[[]byte]("file", key)
	if err != nil {
		f.Fatal(err)
	}
	f.Add("")
	f.Add("e30=--invalid")
	for _, sign := range []func([]byte, time.Time) (string, error){v.Sign, v.SignURL} {
		token, err := sign([]byte{255, 254}, time.Time{})
		if err != nil {
			f.Fatal(err)
		}
		f.Add(token)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 32<<10 {
			return
		}
		// Check accepted wire bytes independently of the verifier's splitter.
		if _, err := v.Verify(raw); err == nil {
			i := len(raw) - sha256.Size*2
			if i < 3 || raw[i-2:i] != "--" {
				t.Fatal("missing signature")
			}
			mac := hmac.New(sha256.New, key)
			mac.Write([]byte(raw[:i-2]))
			if hex.EncodeToString(mac.Sum(nil)) != raw[i:] {
				t.Fatal("invalid signature")
			}
		}
		token, err := v.SignURL([]byte(raw), time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := v.Verify(token); err != nil || string(got) != raw {
			t.Fatal("signed bytes changed", err)
		}
		if _, err := v.Verify("x" + token); err == nil {
			t.Fatal("changed body verified")
		}
	})
}
