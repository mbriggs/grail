package signed

import (
	"crypto"
	"crypto/sha1" // #nosec G505 -- Explicit legacy Rails settings only. The default is SHA-256.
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
	case crypto.MD4, crypto.MD5, crypto.MD5SHA1, crypto.RIPEMD160,
		crypto.SHA3_224, crypto.SHA3_256, crypto.SHA3_384, crypto.SHA3_512,
		crypto.BLAKE2s_256, crypto.BLAKE2b_256, crypto.BLAKE2b_384, crypto.BLAKE2b_512,
		crypto.MLDSAMu:
		// Reject unsupported digests along with unknown numeric identifiers.
	}
	return nil, errors.New("signed: unsupported digest")
}
