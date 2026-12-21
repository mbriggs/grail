package signed

import (
	"bytes"
	"crypto"
	"crypto/pbkdf2"
	"errors"
	"hash"
	"sync"
)

// KeyOptions selects Active Support's PBKDF2 parameters. Zero fields use
// Rails 7 application defaults (SHA256 and 1000 iterations).
type KeyOptions struct {
	Digest     crypto.Hash
	Iterations int
}

// KeyGenerator derives keys from one application secret. Copies share a
// concurrency-safe cache. Only use a fixed set of application salts and sizes.
type KeyGenerator struct {
	state *generatorState
}

type generatorState struct {
	digest     func() hash.Hash
	keys       map[keyRequest]func() ([]byte, error)
	secret     string
	iterations int
	mu         sync.Mutex
}

type keyRequest struct {
	salt string
	size int
}

func (KeyGenerator) String() string     { return "signed.KeyGenerator[redacted]" }
func (g KeyGenerator) GoString() string { return g.String() }

// NewKeyGenerator copies the secret. Use the exact secret_key_base bytes.
func NewKeyGenerator(secret []byte, options KeyOptions) (KeyGenerator, error) {
	if len(secret) < 32 {
		return KeyGenerator{}, errors.New("signed: supply a secret of at least 32 bytes")
	}
	if options.Iterations < 0 {
		return KeyGenerator{}, errors.New("signed: negative iteration count")
	}
	if options.Iterations == 0 {
		options.Iterations = 1000
	}
	digest, err := digestFunc(options.Digest)
	if err != nil {
		return KeyGenerator{}, err
	}
	return KeyGenerator{&generatorState{secret: string(secret), digest: digest, iterations: options.Iterations}}, nil
}

// GenerateKey returns an independent slice. Use 32 bytes for AES-256-GCM
// and 64 to match ActiveSupport::KeyGenerator#generate_key's default.
func (g KeyGenerator) GenerateKey(salt string, size int) ([]byte, error) {
	if g.state == nil || salt == "" || size <= 0 {
		return nil, errors.New("signed: expected a key generator, nonempty salt and positive key length")
	}
	s := g.state
	req := keyRequest{salt, size}
	s.mu.Lock()
	derive := s.keys[req]
	if derive == nil {
		if s.keys == nil {
			s.keys = make(map[keyRequest]func() ([]byte, error))
		}
		derive = sync.OnceValues(func() ([]byte, error) { return s.derive(salt, size) })
		s.keys[req] = derive
	}
	s.mu.Unlock()
	key, err := derive()
	return bytes.Clone(key), err
}

func (s *generatorState) derive(salt string, size int) ([]byte, error) {
	return pbkdf2.Key(s.digest, s.secret, []byte(salt), s.iterations, size)
}

// DeriveKey matches Rails.application.key_generator.generate_key(salt, 32)
// with SHA256 and 1000 iterations. Use a high-entropy application secret.
// Derive once on startup with a distinct salt for each cryptographic use.
func DeriveKey(secret []byte, salt string) ([]byte, error) {
	g, err := NewKeyGenerator(secret, KeyOptions{})
	if err != nil {
		return nil, err
	}
	if salt == "" {
		return nil, errors.New("signed: expected a nonempty salt")
	}
	return g.state.derive(salt, 32)
}

// Verifier derives a 32-byte key for salt and builds a SHA256 verifier
// scoped to purpose. Use a separate salt for each application key.
func (g KeyGenerator) Verifier[T any](salt, purpose string) (*Verifier[T], error) {
	key, err := g.GenerateKey(salt, 32)
	if err != nil {
		return nil, err
	}
	return New[T](purpose, key)
}
