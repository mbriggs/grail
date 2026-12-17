package boot

import (
	"crypto/rand"
	"fmt"
	"os"

	"github.com/mbriggs/grail/signed"
)

// WebKeys keeps redirects and signed room names valid across web processes.
func WebKeys() (signed.KeyGenerator, error) {
	secret := []byte(os.Getenv("SECRET_KEY_BASE"))
	if len(secret) == 0 {
		switch os.Getenv("GRAIL_ENV") {
		case "", "development", "test":
			secret = make([]byte, 32)
			rand.Read(secret)
		}
	}
	keys, err := signed.NewKeyGenerator(secret, signed.KeyOptions{})
	if err != nil {
		return signed.KeyGenerator{}, fmt.Errorf("SECRET_KEY_BASE: %w", err)
	}
	return keys, nil
}
