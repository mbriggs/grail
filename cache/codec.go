package cache

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"encoding/json/v2"
	"errors"
	"hash/crc32"
	"io"

	"github.com/mbriggs/grail/internal/assert"
	"github.com/mbriggs/grail/internal/wirejson"
)

// Codec converts application values to bytes. Decode must leave input unchanged.
type Codec[T any] interface {
	Encode(T) ([]byte, error)
	Decode([]byte) (T, error)
}

type JSON[T any] struct{}

func (JSON[T]) Encode(value T) ([]byte, error) { return json.Marshal(value, wirejson.Stored()) }
func (JSON[T]) Decode(data []byte) (T, error) {
	var value T
	err := json.Unmarshal(data, &value, wirejson.Stored())
	return value, err
}

// Text stores a string's bytes directly, preserving named string types.
type Text[T ~string] struct{}

func (Text[T]) Encode(value T) ([]byte, error) { return []byte(value), nil }
func (Text[T]) Decode(data []byte) (T, error)  { return T(data), nil }

// Bytes wraps opaque binary values for compression and encryption.
// A stored nil slice is read as empty data, as in the byte stores.
type Bytes struct{}

func (Bytes) Encode(data []byte) ([]byte, error) { return data, nil }
func (Bytes) Decode(data []byte) ([]byte, error) { return data, nil }

// Compressor opens a streaming decoder so the store can bound decompression.
// Assign a new format ID when changing compression algorithms.
type Compressor interface {
	Compress([]byte) ([]byte, error)
	Open(io.Reader) (io.ReadCloser, error)
}

type Zlib struct{}

func (Zlib) Compress(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	w := zlib.NewWriter(&buf)
	if _, err := w.Write(data); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (Zlib) Open(r io.Reader) (io.ReadCloser, error) { return zlib.NewReader(r) }

var ErrTooLarge = errors.New("cache: serialized value exceeds size limit")
var ErrCorrupt = errors.New("cache: invalid serialized value")

// Format describes one additional reader for a typed store. IDs are stable
// within a namespace. ID zero reads the original untagged Grail format.
type Format[T any] struct {
	Codec      Codec[T]   // Defaults to JSON.
	Compressor Compressor // Defaults to Zlib.
	ID         uint8
}

var ErrFormat = errors.New("cache: expected distinct format IDs in 0..127")
var ErrUnknownFormat = errors.New("cache: no reader for stored format")

// WithFormats assigns writeID to this view's codec and compressor and replaces
// its additional readers. Only the writer emits new entries. Reads dispatch by
// ID before decompression, without trying another codec after a failure.
func (v Values[T]) WithFormats(writeID uint8, readers ...Format[T]) (Values[T], error) {
	if writeID > 127 {
		return Values[T]{}, ErrFormat
	}
	v.formatID = writeID
	v.readers = make(map[uint8]Format[T], len(readers))
	for _, r := range readers {
		if _, duplicate := v.readers[r.ID]; duplicate || r.ID > 127 || r.ID == writeID {
			return Values[T]{}, ErrFormat
		}
		if r.Codec == nil {
			r.Codec = JSON[T]{}
		}
		v.readers[r.ID] = r
	}
	return v, nil
}

// Byte three holds a seven-bit format ID and a low compression bit.
// Preserve the original checksum for ID zero. Include other IDs in the
// checksum so changing a tag cannot silently select a permissive codec.
func checksum(id uint8, payload []byte) uint32 {
	var sum uint32
	if id != 0 {
		sum = crc32.ChecksumIEEE([]byte{id})
	}
	return crc32.Update(sum, crc32.IEEETable, payload)
}

const signature = "GC\x01"
const headerSize = 8

func (v Values[T]) encode(value T) ([]byte, error) {
	payload, err := v.codec.Encode(value)
	if err != nil {
		return nil, err
	}
	if len(payload) > v.MaxBytes {
		return nil, ErrTooLarge
	}
	header := make([]byte, headerSize)
	copy(header, signature)
	header[3] = v.formatID << 1
	binary.BigEndian.PutUint32(header[4:], checksum(v.formatID, payload))
	if v.CompressThreshold > 0 && len(payload) >= v.CompressThreshold {
		compressed, err := compressor(v.Compressor).Compress(payload)
		if err != nil {
			return nil, err
		}
		if len(compressed) < len(payload) {
			header[3] |= 1
			payload = compressed
		}
	}
	assert.Equal(string(header[:3]), signature, "cache: invalid GC frame")
	assert.Equal(header[3]>>1, v.formatID, "cache: wrong format tag")
	return append(header, payload...), nil //nolint:makezero // Reserve the fixed wire header before appending the payload.
}

func compressor(c Compressor) Compressor {
	if c == nil {
		return Zlib{}
	}
	return c
}

func (v Values[T]) unpack(data []byte) ([]byte, Codec[T], error) {
	if len(data) < headerSize || string(data[:3]) != signature {
		return nil, nil, ErrCorrupt
	}
	id := data[3] >> 1
	codec, c := v.codec, v.Compressor
	if id != v.formatID {
		reader, ok := v.readers[id]
		if !ok {
			return nil, nil, ErrUnknownFormat
		}
		codec, c = reader.Codec, reader.Compressor
	}
	payload := data[headerSize:]
	if len(payload) > v.MaxBytes {
		return nil, nil, ErrTooLarge
	}
	if data[3]&1 != 0 {
		var err error
		payload, err = decompress(payload, c, v.MaxBytes)
		if err != nil {
			return nil, nil, errors.Join(ErrCorrupt, err)
		}
	}
	if checksum(id, payload) != binary.BigEndian.Uint32(data[4:]) {
		return nil, nil, ErrCorrupt
	}
	return payload, codec, nil
}

func (v Values[T]) decode(data []byte) (T, bool) {
	value, err := v.decodeValue(data)
	if err != nil {
		if v.OnDecodeError != nil {
			v.OnDecodeError(err)
		}
		var zero T
		return zero, false
	}
	return value, true
}

func (v Values[T]) decodeValue(data []byte) (T, error) {
	var zero T
	payload, codec, err := v.unpack(data)
	if err != nil {
		return zero, err
	}
	return codec.Decode(payload)
}

func decompress(payload []byte, c Compressor, limit int) ([]byte, error) {
	src := bytes.NewReader(payload)
	r, err := compressor(c).Open(src)
	if err != nil {
		return nil, err
	}
	// Probe one extra byte without allocating based on an untrusted length.
	payload, err = io.ReadAll(io.LimitReader(r, int64(limit)))
	var extra [1]byte
	if err == nil {
		n, readErr := io.ReadFull(r, extra[:])
		if n > 0 {
			err = ErrTooLarge
		} else if readErr != io.EOF {
			err = readErr
		}
	}
	closeErr := r.Close()
	if err != nil || closeErr != nil {
		return nil, errors.Join(err, closeErr)
	}
	if src.Len() != 0 {
		return nil, ErrCorrupt
	}
	return payload, nil
}

// Decompress decodes a single zlib stream up to limit bytes. Trailing data is invalid.
func (z Zlib) Decompress(data []byte, limit int) ([]byte, error) {
	return decompress(data, z, limit)
}
