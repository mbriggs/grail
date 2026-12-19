# Rotate the key behind a packing link

A seller prints a packing slip with a link to a product. Keep yesterday's links working while new slips switch to a new signing key.

## Decide what the link proves {#purpose}

Sign a product ID with the purpose `product/packing`. Use [SignURL](https://pkg.go.dev/github.com/mbriggs/grail/signed#Verifier.SignURL) to put the token in a URL. Anyone holding the token can read its contents. Keep customer information out of it.

The signature tells the shop that it issued the ID for this purpose. Require a signed-in seller and look up the product within that seller's catalog. If a slip should work only once, record its use in the database.

## Rehearse the switch {#rotate}

Create `domain/link_test.go` in the [shop](/guides/getting-started). This test creates disposable keys and advances a simulated clock by a day. It needs no database.

```go
package domain

import (
	"crypto/rand"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mbriggs/grail/signed"
)

func TestPackingLinks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old, next := make([]byte, 32), make([]byte, 32)
		rand.Read(old)
		rand.Read(next)
		verifier := func(keys ...[]byte) *signed.Verifier[int64] {
			v, err := signed.New[int64]("product/packing", keys...)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		expires := time.Now().Add(24 * time.Hour)
		first, err := verifier(old).SignURL(7, expires)
		if err != nil {
			t.Fatal(err)
		}
		both := verifier(old, next)
		id, rotated, err := both.VerifyWithRotation(first)
		if err != nil || id != 7 || !rotated {
			t.Fatal(id, rotated, err)
		}
		second, err := both.SignURL(id, expires)
		if err != nil {
			t.Fatal(err)
		}
		current := verifier(next)
		if _, err := current.Verify(first); !errors.Is(err, signed.ErrInvalid) {
			t.Fatal("accepted a retired key", err)
		}
		if id, err := current.Verify(second); err != nil || id != 7 {
			t.Fatal(id, err)
		}
		time.Sleep(24 * time.Hour)
		if _, err := current.Verify(second); !errors.Is(err, signed.ErrInvalid) {
			t.Fatal("accepted an expired slip", err)
		}
	})
}
```

```bash
go test -count=1 -v ./domain -run '^TestPackingLinks$'
```

All keys passed to the constructor can verify a token. The **last key signs**. The boolean returned by `VerifyWithRotation` means that a fallback key verified this token. Reissuing a link is an application decision. The example preserves the original deadline.

## Roll out across processes {#rollout}

In a running shop, load stable, independent keys from the operator's secret store. Construct each verifier once at startup. Include workers that print slips.

1. Give every process both keys, with the old key last. Wait until every reader accepts the new key.
2. Move the new key to the last position. Wait until every writer has switched.
3. After the last old slip expires, remove the old key.

The overlap assumes a planned rotation. If an old key must stop working immediately, remove it and replace any outstanding slips. A zero deadline leaves a token without an expiry, so waiting alone cannot retire those links.
