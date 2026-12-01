package hasher

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"sync"

	"github.com/zeebo/xxh3"
)

const (
	// DefaultThreshold is 10 MiB; files strictly larger than this use 3-point partial sampling.
	DefaultThreshold int64 = 10 * 1024 * 1024
	// SampleChunkSize is 64 KiB read from the start, middle, and end of large files (192 KiB total).
	SampleChunkSize int64 = 64 * 1024
)

// Algorithm identifies the hash function used for file digests.
type Algorithm string

const (
	AlgoXXH3   Algorithm = "xxh3-64"
	AlgoSHA256 Algorithm = "sha256"
)

// ParseAlgorithm normalizes user-supplied CLI algorithm names.
func ParseAlgorithm(name string) (Algorithm, error) {
	switch name {
	case "xxh3", "xxh3-64", "":
		return AlgoXXH3, nil
	case "sha256":
		return AlgoSHA256, nil
	default:
		return "", fmt.Errorf("unsupported hash algorithm %q (supported: xxh3, sha256)", name)
	}
}

// Result holds the computed hex digest and how it was obtained.
type Result struct {
	Digest string
	Algo   string
	Type   string // "full", "partial", "empty"
}

// Hasher computes full or fast 3-point partial checksums using pooled buffers.
type Hasher struct {
	algo      Algorithm
	threshold int64
	bufPool   sync.Pool
}

// New creates a Hasher with the given algorithm and partial-hash threshold in bytes.
func New(algo Algorithm, threshold int64) *Hasher {
	if threshold <= 0 {
		threshold = DefaultThreshold
	}
	return &Hasher{
		algo:      algo,
		threshold: threshold,
		bufPool: sync.Pool{
			New: func() any {
				b := make([]byte, SampleChunkSize)
				return &b
			},
		},
	}
}

// AlgorithmName returns the canonical algorithm identifier stored in SQLite.
func (h *Hasher) AlgorithmName() string {
	return string(h.algo)
}

// HashFile computes the checksum of the file at path given its stat size.
// Files with size == 0 return the empty digest without opening a file descriptor.
// Files with 0 < size <= threshold are hashed completely.
// Files with size > threshold (and >= 3*SampleChunkSize) use 3-point bounded ReadAt sampling
// combined with the 8-byte little-endian file size.
func (h *Hasher) HashFile(path string, size int64) (Result, error) {
	if size == 0 {
		digest := h.formatSum(h.newHash())
		return Result{
			Digest: digest,
			Algo:   string(h.algo),
			Type:   "empty",
		}, nil
	}

	f, err := os.Open(path)
	if err != nil {
		return Result{}, err
	}
	defer f.Close()

	bufPtr := h.bufPool.Get().(*[]byte)
	buf := *bufPtr
	defer h.bufPool.Put(bufPtr)

	hasher := h.newHash()

	// Use partial sampling only when strictly larger than threshold and large enough for 3 windows.
	if size > h.threshold && size >= 3*SampleChunkSize {
		var sizeBuf [8]byte
		binary.LittleEndian.PutUint64(sizeBuf[:], uint64(size))
		_, _ = hasher.Write(sizeBuf[:])

		offsets := [3]int64{
			0,
			(size / 2) - (SampleChunkSize / 2),
			size - SampleChunkSize,
		}

		for _, off := range offsets {
			if err := readFullAt(f, buf, off); err != nil {
				return Result{}, fmt.Errorf("partial read at offset %d: %w", off, err)
			}
			_, _ = hasher.Write(buf)
		}

		return Result{
			Digest: h.formatSum(hasher),
			Algo:   string(h.algo),
			Type:   "partial",
		}, nil
	}

	if _, err := io.CopyBuffer(hasher, f, buf); err != nil {
		return Result{}, fmt.Errorf("full read: %w", err)
	}

	return Result{
		Digest: h.formatSum(hasher),
		Algo:   string(h.algo),
		Type:   "full",
	}, nil
}

func (h *Hasher) newHash() hash.Hash {
	switch h.algo {
	case AlgoSHA256:
		return sha256.New()
	default:
		return xxh3.New()
	}
}

func (h *Hasher) formatSum(w hash.Hash) string {
	return hex.EncodeToString(w.Sum(nil))
}

// readFullAt ensures len(buf) bytes are read at offset off, failing cleanly if the file shrank mid-scan.
func readFullAt(r io.ReaderAt, buf []byte, off int64) error {
	total := 0
	for total < len(buf) {
		n, err := r.ReadAt(buf[total:], off+int64(total))
		total += n
		if err != nil {
			if errors.Is(err, io.EOF) && total == len(buf) {
				return nil
			}
			return err
		}
		if n == 0 {
			return io.ErrUnexpectedEOF
		}
	}
	return nil
}
