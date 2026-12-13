package signed

import (
	"crypto"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"errors"
	"hash"
)

func digestFunc(id crypto.Hash) (func() hash.Hash, error) {
	switch id {
	case 0, crypto.SHA256:
		return sha256.New, nil
	case crypto.SHA1:
		return sha1.New, nil
	case crypto.SHA224:
		return sha256.New224, nil
	case crypto.SHA384:
		return sha512.New384, nil
	case crypto.SHA512:
		return sha512.New, nil
	case crypto.SHA512_224:
		return sha512.New512_224, nil
	case crypto.SHA512_256:
		return sha512.New512_256, nil
	default:
		return nil, errors.New("signed: unsupported digest")
	}
}
