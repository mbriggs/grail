package cache

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/keyring"
)

// Keyring holds AES-256 keys for cached values. Copies share immutable state.
type Keyring struct {
	masters map[[16]byte][]byte
	active  [16]byte
}

var ErrKeyring = errors.New("cache: expected distinct 32-byte encryption keys")
var ErrDecryption = errors.New("cache: cannot authenticate encrypted value")

// NewKeyring accepts independent random keys. Only the last
// key encrypts. Each new value uses an independently derived encryption key.
func NewKeyring(keys ...[]byte) (Keyring, error) {
	if len(keys) == 0 {
		return Keyring{}, ErrKeyring
	}
	r := Keyring{masters: make(map[[16]byte][]byte, len(keys))}
	for _, key := range keys {
		if len(key) != 32 {
			return Keyring{}, ErrKeyring
		}
		id := keyring.ID(key)
		if _, ok := r.masters[id]; ok {
			return Keyring{}, ErrKeyring
		}
		r.masters[id] = bytes.Clone(key)
		r.active = id
	}
	return r, nil
}

// Encrypted returns a view that only reads and writes authenticated values.
// A zero keyring cannot read or write a value. Use a dedicated namespace.
func (v Values[T]) Encrypted(ring Keyring) Values[T] {
	v.ring = &ring
	v.CompressThreshold = 0
	return v
}

func (p SQLite) binding() (string, version) { return p.Namespace, p.version }
func (s Sharded) binding() (string, version) {
	ns, _ := s.shards.stores[0].binding()
	return ns, s.version
}

// The authenticated header includes a key reference and revision digest.
// A separate presence flag distinguishes an empty version from no version.
const encryptedSignature = "GE\x02"
const keyEnd = len(encryptedSignature) + 16
const encryptedHeader = keyEnd + 1 + sha256.Size

func associatedData(header []byte, namespace, key string) []byte {
	aad := append([]byte("grail/cache/values/"), header...)
	aad = binary.BigEndian.AppendUint64(aad, uint64(len(namespace)))
	aad = append(aad, namespace...)
	return append(aad, key...)
}

func (r Keyring) seal(namespace, key string, revision version, frame []byte) ([]byte, error) {
	id := r.active
	if len(r.masters) == 0 {
		return nil, ErrKeyring
	}
	// Guard the GCM plaintext bound even if MaxBytes was raised.
	if uint64(len(frame)) > ((1<<32)-2)*16 {
		return nil, ErrTooLarge
	}
	salt := make([]byte, 32)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	aead, err := cacheMessageCipher(r.masters[id], salt)
	if err != nil {
		return nil, err
	}
	header := make([]byte, encryptedHeader, encryptedHeader+32+len(frame)+aead.Overhead())
	copy(header, encryptedSignature)
	copy(header[len(encryptedSignature):], id[:])
	if revision.present {
		header[keyEnd] = 1
		digest := sha256.Sum256([]byte(revision.value))
		copy(header[keyEnd+1:], digest[:])
	}
	assert.Equal(string(header[:len(encryptedSignature)]), encryptedSignature, "cache: invalid GE frame")
	header = append(header, salt...)
	// #nosec G407 -- NewGCMWithRandomNonce generates the nonce and requires a nil argument.
	return aead.Seal(header, nil, frame, associatedData(header, namespace, key)), nil
}

func (r Keyring) open(namespace, key string, revision version, data []byte) ([]byte, error) {
	if len(r.masters) == 0 {
		return nil, ErrKeyring
	}
	const headerEnd = encryptedHeader + 32
	if len(data) < headerEnd || !bytes.HasPrefix(data, []byte(encryptedSignature)) || data[keyEnd] > 1 {
		return nil, ErrDecryption
	}
	id := [16]byte(data[len(encryptedSignature):keyEnd])
	master := r.masters[id]
	if master == nil {
		return nil, ErrDecryption
	}
	if revision.present && data[keyEnd] == 1 {
		digest := sha256.Sum256([]byte(revision.value))
		if !bytes.Equal(digest[:], data[keyEnd+1:encryptedHeader]) {
			return nil, ErrDecryption
		}
	}
	aead, err := cacheMessageCipher(master, data[encryptedHeader:headerEnd])
	if err != nil {
		return nil, ErrDecryption
	}
	ciphertext := data[headerEnd:]
	// Authenticate before deciding a frame can be repaired. unpack checks
	// the serialized size before decoding and bounds decompression separately.
	frame, err := aead.Open(nil, nil, ciphertext, associatedData(data[:headerEnd], namespace, key))
	if err != nil {
		return nil, ErrDecryption
	}
	return frame, nil
}

func (v Values[T]) encodeEntry(key string, value T) ([]byte, error) {
	frame, err := v.encode(value)
	if err != nil || v.ring == nil {
		return frame, err
	}
	namespace, revision := v.store.binding()
	return v.ring.seal(namespace, key, revision, frame)
}

func (v Values[T]) decodeEntry(key string, data []byte) (T, bool, error) {
	var zero T
	if v.ring != nil {
		namespace, revision := v.store.binding()
		frame, err := v.ring.open(namespace, key, revision, data)
		if err != nil {
			return zero, false, err
		}
		data = frame
	} else if bytes.HasPrefix(data, []byte("GE")) {
		// Never overwrite an encrypted envelope with a plaintext repair.
		return zero, false, ErrDecryption
	}
	value, ok := v.decode(data)
	return value, ok, nil
}

// cacheMessageCipher derives an independent AES key for each random salt.
func cacheMessageCipher(master, salt []byte) (cipher.AEAD, error) {
	if len(master) != 32 {
		return nil, ErrKeyring
	}
	key, err := hkdf.Key(sha256.New, master, salt, "grail/cache/GE2", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}
