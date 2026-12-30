package resultstore

// The encrypted format, version 1:
//
//	object     = header block...
//	header     = "BALRES" 0x00 0x01 (name and version) | uint32 big-endian
//	             plaintext block size, always 65536
//	block      = AES-256-GCM(plaintext block) with its 16-byte tag
//	nonce      = 3 zero bytes | uint64 big-endian block index | 1 byte that is
//	             1 for the final block and 0 for the others
//	AAD        = header | object key
//
// Every block but the final one holds exactly 65536 plaintext bytes. The final
// block holds 1 to 65536 bytes, and none only when the whole plaintext is empty,
// in which case it is the only block. So a plaintext of n bytes has
// max(1, ceil(n/65536)) blocks and there is exactly one final block, the last.
// The size of the object therefore gives the size of the plaintext.
//
// This is the STREAM construction. The nonce is a counter, which is safe only
// because each object has a random key of its own that seals nothing else:
// Store.Put generates it and nothing takes one from a caller. The final flag
// stops a truncated object from opening, the index stops blocks from moving
// within an object, and the key and the object key in the AAD stop them from
// moving between objects or to another path.

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	magic       = "BALRES\x00\x01"
	headerSize  = len(magic) + 4
	blockSize   = 64 << 10
	tagSize     = 16
	sealedBlock = blockSize + tagSize
	keySize     = 32
	nonceSize   = 12
	// maxBlocks keeps the block index far from wrapping and the invocations of
	// one key inside what GCM allows: 256 TiB.
	maxBlocks = 1 << 32
	// maxEmptyReads bounds a source that returns neither bytes nor an error.
	maxEmptyReads = 100
)

// ErrCorrupt means a stored result is not what was written: truncated,
// reordered, altered, moved to another path or sealed under another key.
var ErrCorrupt = errors.New("resultstore: stored result is corrupt or tampered")

func header() []byte {
	h := make([]byte, headerSize)
	copy(h, magic)
	binary.BigEndian.PutUint32(h[len(magic):], blockSize)
	return h
}

// blockCipher seals and opens the blocks of one object.
type blockCipher struct {
	aead cipher.AEAD
	aad  []byte
}

func newBlockCipher(key []byte, objectKey string) (blockCipher, error) {
	if len(key) != keySize {
		return blockCipher{}, fmt.Errorf("resultstore: the data key must be %d bytes", keySize)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return blockCipher{}, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return blockCipher{}, err
	}
	return blockCipher{aead: aead, aad: append(header(), objectKey...)}, nil
}

func nonce(index uint64, final bool) []byte {
	n := make([]byte, nonceSize)
	binary.BigEndian.PutUint64(n[3:11], index)
	if final {
		n[11] = 1
	}
	return n
}

func (c blockCipher) seal(dst, plain []byte, index uint64, final bool) []byte {
	return c.aead.Seal(dst, nonce(index, final), plain, c.aad)
}

func (c blockCipher) open(dst, sealed []byte, index uint64, final bool) ([]byte, error) {
	plain, err := c.aead.Open(dst, nonce(index, final), sealed, c.aad)
	if err != nil {
		return nil, ErrCorrupt
	}
	return plain, nil
}

// sourceError reports a failed read of the stream under a cipher. It never
// matches io.EOF or io.ErrUnexpectedEOF: the S3 client takes those for the end
// of a stream, and a reader of ours for the end of a result.
func sourceError(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("resultstore: the stream broke off: %v", err) //nolint:errorlint // not wrapped, on purpose
	}
	return fmt.Errorf("resultstore: read: %w", err)
}

// fill reads from r until buf holds len(buf) bytes or r ends. Only a bare
// io.EOF is an end: io.ReadFull would not tell it from a source that failed
// with io.ErrUnexpectedEOF.
func fill(r io.Reader, buf []byte, n int) (int, bool, error) {
	empty := 0
	for n < len(buf) {
		m, err := r.Read(buf[n:])
		n += m
		if err == io.EOF { //nolint:errorlint // a wrapped EOF is a failure
			return n, true, nil
		}
		if err != nil {
			return n, false, sourceError(err)
		}
		if m > 0 {
			empty = 0
		} else if empty++; empty >= maxEmptyReads {
			return n, false, sourceError(io.ErrNoProgress)
		}
	}
	return n, false, nil
}

// encrypter reads the plaintext of src and yields the object. It holds one
// block: a block is sealed once one more byte of src shows that it is not the
// last, or src ends. A source that fails leaves the object without a final
// block, so it never opens.
type encrypter struct {
	blockCipher
	src     io.Reader
	in      []byte // one block and the byte that tells whether it is the last
	n       int
	eof     bool   // src is at its end
	out     []byte // sealed bytes not yet read
	sealed  []byte
	index   uint64
	plain   int64
	final   bool
	failure error
}

func newEncrypter(c blockCipher, src io.Reader) *encrypter {
	return &encrypter{
		blockCipher: c, src: src, out: header(),
		in: make([]byte, blockSize+1), sealed: make([]byte, 0, sealedBlock),
	}
}

func (e *encrypter) Read(p []byte) (int, error) {
	for len(e.out) == 0 {
		switch {
		case e.failure != nil:
			return 0, e.failure
		case e.final:
			return 0, io.EOF
		}
		e.next()
	}
	n := copy(p, e.out)
	e.out = e.out[n:]
	return n, nil
}

// done reports that the whole object, final block included, has been read.
func (e *encrypter) done() bool { return e.final && len(e.out) == 0 }

func (e *encrypter) next() {
	if !e.eof {
		n, eof, err := fill(e.src, e.in, e.n)
		e.n, e.eof = n, eof
		if err != nil {
			e.failure = err
			return
		}
	}
	if e.index >= maxBlocks {
		e.failure = errors.New("resultstore: the result has too many blocks")
		return
	}
	// A source may give its last bytes and its end at once, with more than a
	// block of them.
	size := min(e.n, blockSize)
	e.final = e.eof && e.n <= blockSize
	e.out = e.seal(e.sealed[:0], e.in[:size], e.index, e.final)
	e.index++
	e.plain += int64(size)
	e.n = copy(e.in, e.in[size:e.n])
}

// decrypter reads an object front to back. It returns a block's bytes only once
// the block has authenticated, and io.EOF only after the final block has.
type decrypter struct {
	blockCipher
	src     io.ReadCloser
	in      []byte // one sealed block and the first byte of the next
	n       int
	eof     bool // src is at its end
	buf     []byte
	out     []byte // opened bytes not yet read
	index   uint64
	started bool
	failure error // io.EOF once the final block has authenticated
}

func newDecrypter(c blockCipher, src io.ReadCloser) *decrypter {
	return &decrypter{blockCipher: c, src: src, in: make([]byte, sealedBlock+1), buf: make([]byte, 0, blockSize)}
}

func (d *decrypter) Read(p []byte) (int, error) {
	for len(d.out) == 0 {
		if d.failure != nil {
			return 0, d.failure
		}
		if err := d.next(); err != nil {
			d.failure = err
		}
	}
	n := copy(p, d.out)
	d.out = d.out[n:]
	return n, nil
}

// prime opens the first block, so that a result that cannot be read at all
// fails before a caller has answered anything with it.
func (d *decrypter) prime() error {
	if err := d.next(); err != nil {
		d.failure = err
		return err
	}
	return nil
}

func (d *decrypter) Close() error { return d.src.Close() }

func (d *decrypter) readHeader() error {
	h := make([]byte, headerSize)
	n, _, err := fill(d.src, h, 0)
	if err != nil {
		return err
	}
	if n < len(h) || !bytes.Equal(h, header()) {
		return ErrCorrupt
	}
	d.started = true
	return nil
}

func (d *decrypter) next() error {
	if !d.started {
		if err := d.readHeader(); err != nil {
			return err
		}
	}
	if !d.eof {
		n, eof, err := fill(d.src, d.in, d.n)
		d.n, d.eof = n, eof
		if err != nil {
			return err
		}
	}
	size := min(d.n, sealedBlock)
	final := d.eof && d.n <= sealedBlock
	if size < tagSize || d.index >= maxBlocks {
		return ErrCorrupt
	}
	plain, err := d.open(d.buf[:0], d.in[:size], d.index, final)
	if err != nil {
		return err
	}
	if final && len(plain) == 0 && d.index > 0 {
		return ErrCorrupt
	}
	d.out = plain
	d.index++
	d.n = copy(d.in, d.in[size:d.n])
	if final {
		d.failure = io.EOF
	}
	return nil
}
