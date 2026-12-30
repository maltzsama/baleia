package resultstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"sync"
	"testing"
	"testing/iotest"
)

var sizes = []int{0, 1, 2, blockSize - 1, blockSize, blockSize + 1, 2 * blockSize, 2*blockSize + 1, 11*blockSize + 1234}

// readBoth reads a result front to back and by random access, and fails unless
// both agree; it returns what was read and the first error.
func readBoth(tb testing.TB, s *Store, key string) (sequential []byte, seqErr error, random []byte, randErr error) {
	tb.Helper()
	ctx := context.Background()
	r, err := s.Open(ctx, key)
	if err != nil {
		seqErr = err
	} else {
		sequential, seqErr = io.ReadAll(r)
		_ = r.Close()
	}
	ra, err := s.OpenReaderAt(ctx, key)
	if err != nil {
		return sequential, seqErr, nil, err
	}
	random, randErr = io.ReadAll(ra)
	return sequential, seqErr, random, randErr
}

func TestRoundTrip(t *testing.T) {
	t.Parallel()
	for _, size := range sizes {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			t.Parallel()
			s, objects, _ := testStore(t)
			plain := pattern(size)
			key := put(t, s, plain)

			// One final block, never an empty one after a full one.
			blocks := max(1, (size+blockSize-1)/blockSize)
			stored := objects.data(t, key)
			if want := headerSize + size + blocks*tagSize; len(stored) != want {
				t.Fatalf("object holds %d bytes, want %d", len(stored), want)
			}
			if size >= 16 && bytes.Contains(stored, plain[:16]) {
				t.Fatal("the object holds plaintext")
			}

			seq, seqErr, random, randErr := readBoth(t, s, key)
			if seqErr != nil || randErr != nil {
				t.Fatalf("read: %v / %v", seqErr, randErr)
			}
			if !bytes.Equal(seq, plain) || !bytes.Equal(random, plain) {
				t.Fatalf("read %d and %d bytes, want the %d written", len(seq), len(random), size)
			}
			ra, err := s.OpenReaderAt(context.Background(), key)
			if err != nil || ra.Size() != int64(size) {
				t.Fatalf("Size = %v, %v; want %d", ra, err, size)
			}

			// Short reads and tiny sources give the same object bytes back.
			r, err := s.Open(context.Background(), key)
			if err != nil {
				t.Fatal(err)
			}
			if err := iotest.TestReader(r, plain); err != nil && size <= blockSize+1 {
				t.Errorf("sequential reader: %v", err)
			}
			if size <= blockSize+1 {
				if err := iotest.TestReader(ra, plain); err != nil {
					t.Errorf("random access reader: %v", err)
				}
			}
		})
	}
}

// TestPutOneByteAtATime: how the source splits its bytes does not change where
// blocks end.
func TestPutOneByteAtATime(t *testing.T) {
	t.Parallel()
	for _, size := range []int{0, 1, blockSize, blockSize + 1} {
		s, objects, _ := testStore(t)
		plain := pattern(size)
		for name, src := range map[string]io.Reader{
			"one byte":     iotest.OneByteReader(bytes.NewReader(plain)),
			"data and EOF": iotest.DataErrReader(bytes.NewReader(plain)),
		} {
			key, _, err := s.Put(context.Background(), "3d6f1c2e-0000-4000-8000-000000000001", 0, 0, src)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if got, want := len(objects.data(t, key)), headerSize+size+max(1, (size+blockSize-1)/blockSize)*tagSize; got != want {
				t.Errorf("%s: %d bytes, object holds %d, want %d", name, size, got, want)
			}
		}
	}
}

// mustFail asserts that neither way of reading returns the altered object, and
// that the sequential reader returns only bytes of blocks that precede the
// damage.
func mustFail(tb testing.TB, s *Store, key string, plain []byte) {
	tb.Helper()
	seq, seqErr, random, randErr := readBoth(tb, s, key)
	if !errors.Is(seqErr, ErrCorrupt) {
		tb.Errorf("sequential read: %v, want ErrCorrupt", seqErr)
	}
	if !errors.Is(randErr, ErrCorrupt) {
		tb.Errorf("random access: %v, want ErrCorrupt", randErr)
	}
	if !bytes.HasPrefix(plain, seq) || !bytes.HasPrefix(plain, random) {
		tb.Error("returned bytes that were never written")
	}
}

func TestTamper(t *testing.T) {
	t.Parallel()
	size := 3*blockSize + 100
	s, objects, keys := testStore(t)
	plain := pattern(size)
	key := put(t, s, plain)
	original := objects.data(t, key)

	block := func(i int) (int, int) {
		start := headerSize + i*sealedBlock
		return start, min(start+sealedBlock, len(original))
	}
	cases := map[string]func(o []byte) []byte{
		"magic":                  func(o []byte) []byte { o[0] ^= 1; return o },
		"version":                func(o []byte) []byte { o[7]++; return o },
		"block size":             func(o []byte) []byte { o[11] ^= 1; return o },
		"hostile block size":     func(o []byte) []byte { copy(o[8:12], []byte{0xff, 0xff, 0xff, 0xff}); return o },
		"trailing byte":          func(o []byte) []byte { return append(o, 0) },
		"trailing block":         func(o []byte) []byte { a, b := block(0); return append(o, o[a:b]...) },
		"trailing final block":   func(o []byte) []byte { a, b := block(3); return append(o, o[a:b]...) },
		"last byte cut":          func(o []byte) []byte { return o[:len(o)-1] },
		"only the header":        func(o []byte) []byte { return o[:headerSize] },
		"part of the header":     func(o []byte) []byte { return o[:5] },
		"nothing":                func([]byte) []byte { return nil },
		"header and a short tag": func(o []byte) []byte { return o[:headerSize+tagSize-1] },
		"blocks swapped": func(o []byte) []byte {
			a, b := block(0)
			c, d := block(1)
			first := bytes.Clone(o[a:b])
			copy(o[a:b], o[c:d])
			copy(o[c:d], first)
			return o
		},
		"block repeated": func(o []byte) []byte {
			a, b := block(0)
			c, d := block(1)
			copy(o[c:d], o[a:b])
			return o
		},
		"block removed": func(o []byte) []byte {
			a, b := block(1)
			return append(o[:a], o[b:]...)
		},
		"final block removed": func(o []byte) []byte { a, _ := block(3); return o[:a] },
	}
	for i := range 4 {
		a, b := block(i)
		cases[fmt.Sprintf("first byte of block %d", i)] = func(o []byte) []byte { o[a] ^= 1; return o }
		cases[fmt.Sprintf("tag of block %d", i)] = func(o []byte) []byte { o[b-1] ^= 1; return o }
		// Truncation at, and on both sides of, every block boundary.
		for _, cut := range []int{a, a + 1, b - 1} {
			if cut < len(original) {
				cases[fmt.Sprintf("cut at %d", cut)] = func(o []byte) []byte { return o[:cut] }
			}
		}
	}
	for name, alter := range cases {
		// A bucket of its own for each, so that they run at once.
		bucket := newFakeObjects()
		bucket.set(key, alter(bytes.Clone(original)))
		altered := New(bucket, keys, s.keyring)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mustFail(t, altered, key, plain)
		})
	}

	if got := objects.data(t, key); !bytes.Equal(got, original) {
		t.Fatal("a case altered the original")
	}
	if seq, err, _, _ := readBoth(t, s, key); err != nil || !bytes.Equal(seq, plain) {
		t.Fatalf("the untouched object no longer reads: %v", err)
	}
}

// TestMiddleReadDetectsTruncation: a reader that never reaches the end still
// learns that the end is gone.
func TestMiddleReadDetectsTruncation(t *testing.T) {
	t.Parallel()
	s, objects, _ := testStore(t)
	key := put(t, s, pattern(4*blockSize))
	o := objects.data(t, key)
	for name, cut := range map[string]int{"a whole block": sealedBlock, "one byte": 1} {
		objects.set(key, o[:len(o)-cut])
		if _, err := s.OpenReaderAt(context.Background(), key); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s gone: OpenReaderAt = %v, want ErrCorrupt", name, err)
		}
	}
}

// TestSwapBetweenObjects: a block, or a whole object, of another result does
// not open, even with that result's data key row copied too.
func TestSwapBetweenObjects(t *testing.T) {
	t.Parallel()
	s, objects, keys := testStore(t)
	plain := pattern(2*blockSize + 10)
	first, second := put(t, s, plain), put(t, s, plain)
	a, b := objects.data(t, first), objects.data(t, second)

	mixed := bytes.Clone(a)
	copy(mixed[headerSize:headerSize+sealedBlock], b[headerSize:])
	objects.set(first, mixed)
	mustFail(t, s, first, plain)

	// The other object copied to this path.
	objects.set(first, b)
	mustFail(t, s, first, plain)

	// The same object and its key row copied to another path: the key is bound
	// to the object key.
	moved := first[:len(first)-len(".arrow.enc")] + "0.arrow.enc"
	objects.set(moved, a)
	keys.rows[moved] = keys.rows[first]
	if _, err := s.Open(context.Background(), moved); !errors.Is(err, ErrKeyUnavailable) {
		t.Errorf("Open of a copied result = %v, want ErrKeyUnavailable", err)
	}
}

// TestObjectBoundToPath: even under the right data key, an object does not open
// under another object key.
func TestObjectBoundToPath(t *testing.T) {
	t.Parallel()
	dataKey := make([]byte, keySize)
	here, err := newBlockCipher(dataKey, "query-results/a")
	if err != nil {
		t.Fatal(err)
	}
	there, err := newBlockCipher(dataKey, "query-results/b")
	if err != nil {
		t.Fatal(err)
	}
	object, err := io.ReadAll(newEncrypter(here, bytes.NewReader([]byte("rows"))))
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.ReadAll(newDecrypter(there, io.NopCloser(bytes.NewReader(object))))
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("read under another object key = %v, want ErrCorrupt", err)
	}
}

// TestForgedEmptyFinalBlock: only an empty result has an empty block.
func TestForgedEmptyFinalBlock(t *testing.T) {
	t.Parallel()
	c, err := newBlockCipher(make([]byte, keySize), "query-results/a")
	if err != nil {
		t.Fatal(err)
	}
	object := c.seal(header(), pattern(blockSize), 0, false)
	object = c.seal(object, nil, 1, true)
	if _, err := io.ReadAll(newDecrypter(c, io.NopCloser(bytes.NewReader(object)))); !errors.Is(err, ErrCorrupt) {
		t.Errorf("sequential = %v, want ErrCorrupt", err)
	}
	if _, err := newBlockReader(c, bytes.NewReader(object), int64(len(object))); !errors.Is(err, ErrCorrupt) {
		t.Errorf("random access = %v, want ErrCorrupt", err)
	}
}

func TestBlockIndexLimit(t *testing.T) {
	t.Parallel()
	c, err := newBlockCipher(make([]byte, keySize), "query-results/a")
	if err != nil {
		t.Fatal(err)
	}
	e := newEncrypter(c, bytes.NewReader(pattern(10)))
	e.index = maxBlocks
	if _, err := io.ReadAll(e); err == nil || e.done() {
		t.Fatalf("encrypting past the last block index = %v", err)
	}
}

func TestLayoutHostileSizes(t *testing.T) {
	t.Parallel()
	h := int64(headerSize)
	for _, size := range []int64{
		-1 << 63, -1, 0, 1, h, h + tagSize - 1,
		h + sealedBlock + tagSize, // an empty block after a full one
		h + sealedBlock + 1,       // shorter than a tag
		1<<63 - 1,
	} {
		if _, _, err := layout(size); !errors.Is(err, ErrCorrupt) {
			t.Errorf("layout(%d) = %v, want ErrCorrupt", size, err)
		}
	}
	// A size far beyond the object is refused without allocating for it.
	c, err := newBlockCipher(make([]byte, keySize), "query-results/a")
	if err != nil {
		t.Fatal(err)
	}
	object, err := io.ReadAll(newEncrypter(c, bytes.NewReader(nil)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newBlockReader(c, bytes.NewReader(object), h+int64(1000*sealedBlock)); !errors.Is(err, ErrCorrupt) {
		t.Errorf("overstated size = %v, want ErrCorrupt", err)
	}
}

func TestReadAtContract(t *testing.T) {
	t.Parallel()
	s, objects, _ := testStore(t)
	size := 20*blockSize + 77
	plain := pattern(size)
	ra, err := s.OpenReaderAt(context.Background(), put(t, s, plain))
	if err != nil {
		t.Fatal(err)
	}

	check := func(off int64, n int) {
		t.Helper()
		p := make([]byte, n)
		got, err := ra.ReadAt(p, off)
		want := 0
		if off < int64(size) {
			want = min(n, size-int(off))
		}
		if got != want {
			t.Errorf("ReadAt(%d, %d) = %d, want %d", off, n, got, want)
			return
		}
		if (got < n) != (err != nil) && !(got == n && errors.Is(err, io.EOF)) {
			t.Errorf("ReadAt(%d, %d) err = %v", off, n, err)
		}
		if got > 0 && !bytes.Equal(p[:got], plain[off:off+int64(got)]) {
			t.Errorf("ReadAt(%d, %d) returned other bytes", off, n)
		}
	}
	for _, off := range []int64{0, 1, blockSize - 1, blockSize, blockSize + 1, int64(size) - 1, int64(size), int64(size) + 1, 1<<63 - 1} {
		for _, n := range []int{0, 1, 2, blockSize, 3*blockSize + 5, size + 10} {
			if n == 0 {
				if got, _ := ra.ReadAt(nil, off); got != 0 {
					t.Errorf("empty ReadAt = %d", got)
				}
				continue
			}
			check(off, n)
		}
	}
	if n, err := ra.ReadAt(make([]byte, 1), -1); n != 0 || err == nil {
		t.Errorf("negative offset = %v", err)
	}

	// Cached and uncached blocks mixed, under the race detector.
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewPCG(uint64(g), 1))
			for range 200 {
				off := r.IntN(size)
				p := make([]byte, 1+r.IntN(3*blockSize))
				n, err := ra.ReadAt(p, int64(off))
				if err != nil && !errors.Is(err, io.EOF) {
					t.Error(err)
					return
				}
				if !bytes.Equal(p[:n], plain[off:off+n]) {
					t.Errorf("concurrent ReadAt(%d) returned other bytes", off)
					return
				}
			}
		}()
	}
	wg.Wait()

	// One ranged read per call that misses the cache, none for a hit.
	p := make([]byte, 6*blockSize)
	ra2, err := s.OpenReaderAt(context.Background(), put(t, s, plain))
	if err != nil {
		t.Fatal(err)
	}
	before := objects.reads
	if _, err := ra2.ReadAt(p, 100); err != nil {
		t.Fatal(err)
	}
	if got := objects.reads - before; got != 1 {
		t.Errorf("a read over 7 blocks made %d ranged reads, want 1", got)
	}
	before = objects.reads
	for range 100 {
		if _, err := ra2.ReadAt(p[:8], 2*blockSize); err != nil {
			t.Fatal(err)
		}
	}
	if got := objects.reads - before; got != 0 {
		t.Errorf("100 small reads of a cached block made %d ranged reads", got)
	}
}

// TestSourceFailure: a source that fails, however it fails, never produces an
// object that reads as complete, and leaves no key behind.
func TestSourceFailure(t *testing.T) {
	t.Parallel()
	boom := errors.New("aborted")
	for name, cause := range map[string]error{
		"error":          boom,
		"unexpected EOF": io.ErrUnexpectedEOF,
		"wrapped EOF":    fmt.Errorf("pipe: %w", io.EOF),
	} {
		for _, size := range []int{0, 1, blockSize, blockSize + 1, 3 * blockSize} {
			t.Run(fmt.Sprintf("%s after %d", name, size), func(t *testing.T) {
				t.Parallel()
				c, err := newBlockCipher(make([]byte, keySize), "query-results/a")
				if err != nil {
					t.Fatal(err)
				}
				src := io.MultiReader(bytes.NewReader(pattern(size)), iotest.ErrReader(cause))
				enc := newEncrypter(c, src)
				object, err := io.ReadAll(enc)
				if err == nil || enc.done() {
					t.Fatal("a failed source was encrypted as complete")
				}
				if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
					t.Fatalf("the failure reads as the end of a stream: %v", err)
				}
				if len(object) > headerSize {
					if _, err := io.ReadAll(newDecrypter(c, io.NopCloser(bytes.NewReader(object)))); !errors.Is(err, ErrCorrupt) {
						t.Fatalf("what was emitted reads as %v, want ErrCorrupt", err)
					}
				}

				s, objects, keys := testStore(t)
				key, _, err := s.Put(context.Background(), "3d6f1c2e-0000-4000-8000-000000000001", 0, 0,
					io.MultiReader(bytes.NewReader(pattern(size)), iotest.ErrReader(cause)))
				if err == nil || key != "" {
					t.Fatalf("Put = %q, %v", key, err)
				}
				if len(objects.keys()) != 0 || len(keys.rows) != 0 {
					t.Fatalf("left %d objects and %d keys", len(objects.keys()), len(keys.rows))
				}
			})
		}
	}
	// The caller still recognises its own abort.
	s, _, _ := testStore(t)
	_, _, err := s.Put(context.Background(), "3d6f1c2e-0000-4000-8000-000000000001", 0, 0, iotest.ErrReader(boom))
	if !errors.Is(err, boom) {
		t.Errorf("Put = %v, want the source's error", err)
	}
}

func TestSilentSource(t *testing.T) {
	t.Parallel()
	if _, _, err := fill(silentReader{}, make([]byte, 1), 0); !errors.Is(err, io.ErrNoProgress) {
		t.Fatalf("fill = %v, want io.ErrNoProgress", err)
	}
}

type silentReader struct{}

func (silentReader) Read([]byte) (int, error) { return 0, nil }

func FuzzReader(f *testing.F) {
	c, err := newBlockCipher(make([]byte, keySize), "query-results/fuzz")
	if err != nil {
		f.Fatal(err)
	}
	valid := map[string]bool{}
	var plains [][]byte
	for _, size := range []int{0, 1, 100, blockSize, blockSize + 1} {
		object, err := io.ReadAll(newEncrypter(c, bytes.NewReader(pattern(size))))
		if err != nil {
			f.Fatal(err)
		}
		valid[string(object)] = true
		plains = append(plains, pattern(size))
		f.Add(object, int64(0), 10)
		f.Add(object[:len(object)-1], int64(5), 100)
	}
	f.Add(header(), int64(-1), 1)
	f.Fuzz(func(t *testing.T, object []byte, off int64, n int) {
		out, err := io.ReadAll(newDecrypter(c, io.NopCloser(bytes.NewReader(object))))
		if (err == nil) != valid[string(object)] {
			t.Fatalf("sequential read of %d bytes: %v", len(object), err)
		}
		if err != nil && !errors.Is(err, ErrCorrupt) {
			t.Fatalf("sequential error = %v", err)
		}
		known := false
		for _, p := range plains {
			known = known || bytes.HasPrefix(p, out)
		}
		if !known {
			t.Fatal("returned bytes that were never written")
		}
		r, err := newBlockReader(c, bytes.NewReader(object), int64(len(object)))
		if err != nil {
			return
		}
		p := make([]byte, min(max(n, 0), 3*blockSize))
		if _, err := r.ReadAt(p, off); err != nil && !errors.Is(err, io.EOF) && off >= 0 && !errors.Is(err, ErrCorrupt) {
			t.Fatalf("ReadAt = %v", err)
		}
	})
}
