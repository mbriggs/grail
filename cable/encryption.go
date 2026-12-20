package cable

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"io"
	"maps"
	"time"

	"github.com/mbriggs/grail/internal/errtree"
	"github.com/mbriggs/grail/internal/keyring"
)

var (
	ErrEncryption = errors.New("cable: encryption requires distinct 32-byte keys and a positive size limit")
	ErrDecryption = errors.New("cable: cannot authenticate message")
	ErrTooLarge   = errors.New("cable: message exceeds encryption size limit")
)

// Encryption configures retained payloads. Configure a copy before sharing it.
type Encryption struct {
	legacy       map[string]int64
	ring         keyring.Ring
	MaxBytes     int // Maximum uncompressed payload size, initially 16 MiB.
	legacyWrites bool
	Compress     bool // Try zlib for payloads larger than 140 bytes.
}

// NewEncryption uses the last key for writes. Rotate before 2^32 encryptions
// per key across processes. Use independent random keys for each application.
func NewEncryption(keys ...[]byte) (Encryption, error) {
	ring, err := keyring.New(keys...)
	if err != nil {
		return Encryption{}, ErrEncryption
	}
	return Encryption{ring: ring, MaxBytes: 16 << 20, Compress: true}, nil
}

// WithLegacyWrites emits the previous key identifier until all readers have upgraded.
func (e Encryption) WithLegacyWrites() Encryption {
	e.legacyWrites = true
	return e
}

// WithPlaintextThrough accepts historical plaintext up to the last position
// written before encryption was enabled. Zero removes the exception.
func (e Encryption) WithPlaintextThrough(topic string, last int64) Encryption {
	e.legacy = maps.Clone(e.legacy)
	if last <= 0 {
		delete(e.legacy, topic)
		return e
	}
	if e.legacy == nil {
		e.legacy = make(map[string]int64)
	}
	e.legacy[topic] = last
	return e
}

const signature = "GL\x01"
const headerSize = len(signature) + 1 + 16

func associatedData(header []byte, topic string) []byte {
	aad := append([]byte("grail/cable/messages/"), header...)
	return append(aad, topic...)
}

func (e Encryption) validateSize(n int) error {
	if e.ring.Empty() || e.MaxBytes <= 0 {
		return ErrEncryption
	}
	if n < 0 || n > e.MaxBytes || int64(n) > ((1<<32)-2)*16 {
		return ErrTooLarge
	}
	return nil
}

func (e Encryption) seal(topic string, data []byte) ([]byte, error) {
	if err := validateTopic(topic); err != nil {
		return nil, err
	}
	if err := e.validateSize(len(data)); err != nil {
		return nil, err
	}
	id, aead := e.ring.Active()
	if e.legacyWrites {
		id, aead = e.ring.LegacyActive()
	}
	var flag byte
	if e.Compress && len(data) > 140 {
		var b bytes.Buffer
		w := zlib.NewWriter(&b)
		if _, err := w.Write(data); err != nil {
			return nil, err
		}
		if err := w.Close(); err != nil {
			return nil, err
		}
		if b.Len() < len(data) {
			data = b.Bytes()
			flag = 1
		}
	}
	header := make([]byte, headerSize, headerSize+len(data)+aead.Overhead())
	copy(header, signature)
	header[len(signature)] = flag
	copy(header[len(signature)+1:], id[:])
	// #nosec G407 -- The keyring uses NewGCMWithRandomNonce, which requires a nil nonce.
	return aead.Seal(header, nil, data, associatedData(header, topic)), nil
}

func (e Encryption) open(topic string, m Message) ([]byte, error) {
	if e.ring.Empty() || e.MaxBytes <= 0 {
		return nil, ErrEncryption
	}
	raw := m.Payload
	// Legacy broadcasts are arbitrary binary data, including valid-looking
	// envelope prefixes. Only the configured position determines the format.
	if m.Position > 0 && m.Position <= e.legacy[topic] {
		if len(raw) > e.MaxBytes {
			return nil, ErrTooLarge
		}
		return raw, nil
	}
	if len(raw) < headerSize || !bytes.HasPrefix(raw, []byte(signature)) || raw[len(signature)] > 1 {
		return nil, ErrDecryption
	}
	aead := e.ring.Lookup([16]byte(raw[len(signature)+1 : headerSize]))
	if aead == nil {
		return nil, ErrDecryption
	}
	body := raw[headerSize:]
	if len(body)-aead.Overhead() > e.MaxBytes {
		return nil, ErrTooLarge
	}
	plain, err := aead.Open(nil, nil, body, associatedData(raw[:headerSize], topic))
	if err != nil {
		return nil, ErrDecryption
	}
	if raw[len(signature)] == 0 {
		return plain, nil
	}
	return e.decompress(plain)
}
func (e Encryption) decompress(plain []byte) (decoded []byte, failure error) {
	source := bytes.NewReader(plain)
	r, err := zlib.NewReader(source)
	if err != nil {
		return nil, ErrDecryption
	}
	defer func() {
		if closeErr := r.Close(); closeErr != nil && failure == nil {
			decoded, failure = nil, ErrDecryption
		}
	}()
	decoded, err = io.ReadAll(io.LimitReader(r, int64(e.MaxBytes)))
	if err != nil {
		return nil, ErrDecryption
	}
	var extra [1]byte
	n, err := io.ReadFull(r, extra[:])
	if n > 0 {
		return nil, ErrTooLarge
	}
	if !errtree.Exact(err, io.EOF) || source.Len() != 0 {
		return nil, ErrDecryption
	}
	return decoded, nil
}

type messageLog interface {
	Reader
	batchReader
	BatchStore
	TrimOlderThan(context.Context, time.Duration, int) (int64, error)
	Broadcast(context.Context, string, []byte) (int64, error)
}

// EncryptedLog preserves the store's transaction and ordering semantics.
// Use Postgres.Encrypted or SQLite.Encrypted to construct it.
type EncryptedLog struct {
	store      messageLog
	encryption Encryption
}

func (p SQLite) Encrypted(e Encryption) EncryptedLog { return EncryptedLog{p, e} }

func (l EncryptedLog) validateSize(n int) error {
	return l.encryption.validateSize(n)
}

func (l EncryptedLog) Head(ctx context.Context, topic string) (int64, error) {
	if err := l.validateSize(0); err != nil {
		return 0, err
	}
	return l.store.Head(ctx, topic)
}

func (l EncryptedLog) Trim(ctx context.Context, before time.Time, limit int) (int64, error) {
	return l.store.Trim(ctx, before, limit)
}

func (l EncryptedLog) TrimOlderThan(ctx context.Context, age time.Duration, limit int) (int64, error) {
	return l.store.TrimOlderThan(ctx, age, limit)
}

func (l EncryptedLog) Broadcast(ctx context.Context, topic string, payload []byte) (int64, error) {
	data, err := l.encryption.seal(topic, payload)
	if err != nil {
		return 0, err
	}
	return l.store.Broadcast(ctx, topic, data)
}

func (l EncryptedLog) BroadcastBatch(ctx context.Context, batch []Broadcast) error {
	if err := l.validateSize(0); err != nil {
		return err
	}
	sealed := make([]Broadcast, len(batch))
	for i, b := range batch {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := l.encryption.seal(b.Topic, b.Payload)
		if err != nil {
			return err
		}
		sealed[i] = Broadcast{b.Topic, data}
	}
	return l.store.BroadcastBatch(ctx, sealed)
}

func (l EncryptedLog) decrypt(topic string, messages []Message) ([]Message, error) {
	for i, m := range messages {
		data, err := l.encryption.open(topic, m)
		if err != nil {
			return nil, err
		}
		messages[i].Payload = data
	}
	return messages, nil
}

func (l EncryptedLog) Read(ctx context.Context, topic string, after int64, limit int) ([]Message, error) {
	if err := l.validateSize(0); err != nil {
		return nil, err
	}
	messages, err := l.store.Read(ctx, topic, after, limit)
	if err != nil {
		return nil, err
	}
	return l.decrypt(topic, messages)
}

func (l EncryptedLog) readMany(ctx context.Context, cursors []cursor, limit int) ([]readResult, error) {
	if err := l.validateSize(0); err != nil {
		return nil, err
	}
	results, err := l.store.readMany(ctx, cursors, limit)
	if err != nil {
		return nil, err
	}
	if len(results) != len(cursors) {
		return nil, errors.New("cable: expected one result per cursor")
	}
	for i, c := range cursors {
		r := &results[i]
		if r.err == nil {
			r.messages, r.err = l.decrypt(c.topic, r.messages)
		}
	}
	return results, nil
}
