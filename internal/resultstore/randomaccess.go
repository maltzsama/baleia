package resultstore

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
)

// cachedBlocks bounds the opened blocks a reader keeps: the Arrow file reader
// reads a footer and message headers a few bytes at a time.
const cachedBlocks = 8

// layout derives, from the size of an object, how many blocks it has and how
// many plaintext bytes they hold.
func layout(objectSize int64) (blocks, plain int64, err error) {
	body := objectSize - int64(headerSize)
	if body < tagSize {
		return 0, 0, ErrCorrupt
	}
	blocks = body / sealedBlock
	if body%sealedBlock != 0 {
		blocks++
	}
	last := body - (blocks-1)*sealedBlock - tagSize
	if blocks > maxBlocks || last < 0 || (last == 0 && blocks > 1) {
		return 0, 0, ErrCorrupt
	}
	return blocks, (blocks-1)*blockSize + last, nil
}

type cachedBlock struct {
	index int64
	plain []byte // never written again once cached
}

// blockReader is the io.ReaderAt of an object's plaintext. It is safe for
// concurrent use when src is.
type blockReader struct {
	blockCipher
	src    io.ReaderAt
	blocks int64
	size   int64 // of the plaintext

	mu    sync.Mutex
	cache []cachedBlock // most recently used last
}

// newBlockReader checks the header and authenticates the final block, so a
// truncated or extended object is refused even by a caller that only reads its
// middle. objectSize is what the store says the object holds.
func newBlockReader(c blockCipher, src io.ReaderAt, objectSize int64) (*blockReader, error) {
	blocks, plain, err := layout(objectSize)
	if err != nil {
		return nil, err
	}
	r := &blockReader{blockCipher: c, src: src, blocks: blocks, size: plain}
	h := make([]byte, headerSize)
	if err := r.readObject(h, 0); err != nil {
		return nil, err
	}
	if string(h) != string(header()) {
		return nil, ErrCorrupt
	}
	if err := r.fetch(blocks-1, blocks-1, func(int64, []byte) {}); err != nil {
		return nil, err
	}
	return r, nil
}

// readObject fills p from the object at off, which lies inside its size.
func (r *blockReader) readObject(p []byte, off int64) error {
	n, err := r.src.ReadAt(p, off)
	switch {
	case n == len(p):
		return nil
	case err == nil || errors.Is(err, io.EOF):
		return ErrCorrupt // shorter than its size
	}
	return fmt.Errorf("resultstore: read: %w", err)
}

// fetch reads blocks lo to hi with one read of the object, opens them, caches
// the last ones and passes each to use.
func (r *blockReader) fetch(lo, hi int64, use func(index int64, plain []byte)) error {
	start := int64(headerSize) + lo*sealedBlock
	stop := int64(headerSize) + (hi+1)*sealedBlock
	if hi == r.blocks-1 {
		stop = int64(headerSize) + r.size + r.blocks*tagSize
	}
	sealed := make([]byte, stop-start)
	if err := r.readObject(sealed, start); err != nil {
		return err
	}
	for i := lo; i <= hi; i++ {
		n := min(len(sealed), sealedBlock)
		plain, err := r.open(nil, sealed[:n], uint64(i), i == r.blocks-1) //nolint:gosec // 0 <= i < maxBlocks
		if err != nil {
			return err
		}
		sealed = sealed[n:]
		if i > hi-cachedBlocks {
			r.keep(i, plain)
		}
		use(i, plain)
	}
	return nil
}

func (r *blockReader) cached(index int64) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, b := range r.cache {
		if b.index == index {
			r.cache = append(slices.Delete(r.cache, i, i+1), b)
			return b.plain
		}
	}
	return nil
}

func (r *blockReader) keep(index int64, plain []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if slices.ContainsFunc(r.cache, func(b cachedBlock) bool { return b.index == index }) {
		return
	}
	if len(r.cache) == cachedBlocks {
		r.cache = slices.Delete(r.cache, 0, 1)
	}
	r.cache = append(r.cache, cachedBlock{index, plain})
}

// ReadAt reads the plaintext at off. The blocks it covers that are not cached
// are read from the object in one request.
func (r *blockReader) ReadAt(p []byte, off int64) (int, error) {
	switch {
	case off < 0:
		return 0, errors.New("resultstore: negative offset")
	case len(p) == 0:
		return 0, nil
	case off >= r.size:
		return 0, io.EOF
	}
	want := int(min(int64(len(p)), r.size-off))
	out := p[:want]
	copyBlock := func(index int64, plain []byte) {
		at := index*blockSize - off // where the block starts in out
		if at < 0 {
			copy(out, plain[-at:])
		} else {
			copy(out[at:], plain)
		}
	}
	lo, hi := int64(-1), int64(-1)
	for i := off / blockSize; i <= (off+int64(want)-1)/blockSize; i++ {
		if plain := r.cached(i); plain != nil {
			copyBlock(i, plain)
			continue
		}
		if lo < 0 {
			lo = i
		}
		hi = i
	}
	if lo >= 0 {
		if err := r.fetch(lo, hi, copyBlock); err != nil {
			return 0, err
		}
	}
	if want < len(p) {
		return want, io.EOF
	}
	return want, nil
}
