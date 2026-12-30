package resultstore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/crypto"
	"github.com/maltzsama/baleia/internal/storage"
)

const (
	testKeyA = "key-a-0123456789abcdef0123456789abcdef"
	testKeyB = "key-b-0123456789abcdef0123456789abcdef"
)

type fakeObject struct {
	data     []byte
	modified time.Time
}

// fakeObjects is an in-memory bucket. reads counts the ranged reads.
type fakeObjects struct {
	mu      sync.Mutex
	objects map[string]fakeObject
	reads   int
	read    int64 // bytes returned by ranged reads

	putErr    error
	batches   []int
	deleteErr map[string]error
	listErr   error
	now       time.Time
}

func newFakeObjects() *fakeObjects {
	return &fakeObjects{objects: map[string]fakeObject{}, deleteErr: map[string]error{}, now: time.Now()}
}

// PutStream reads r the way the S3 client does: io.ErrUnexpectedEOF from the
// reader is taken as the end of the stream.
func (f *fakeObjects) PutStream(ctx context.Context, key string, r io.Reader, _ string) (int64, error) {
	var buf bytes.Buffer
	chunk := make([]byte, 5000)
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		n, err := r.Read(chunk)
		buf.Write(chunk[:n])
		if err == io.EOF || err == io.ErrUnexpectedEOF { //nolint:errorlint // as the S3 client compares them
			break
		}
		if err != nil {
			return 0, err
		}
	}
	if f.putErr != nil {
		return 0, f.putErr
	}
	f.set(key, buf.Bytes())
	return int64(buf.Len()), nil
}

func (f *fakeObjects) set(key string, data []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = fakeObject{data: bytes.Clone(data), modified: f.now}
}

func (f *fakeObjects) data(tb testing.TB, key string) []byte {
	tb.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.objects[key]
	if !ok {
		tb.Fatal("no such object")
	}
	return bytes.Clone(o.data)
}

func (f *fakeObjects) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.objects))
	for k := range f.objects {
		out = append(out, k)
	}
	return out
}

func (f *fakeObjects) GetReader(_ context.Context, key string) (io.ReadCloser, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.objects[key]
	if !ok {
		return nil, "", storage.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(o.data)), "application/octet-stream", nil
}

func (f *fakeObjects) ReaderAt(_ context.Context, key string) (ObjectReader, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.objects[key]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return &countingReaderAt{f: f, r: bytes.NewReader(o.data)}, nil
}

type countingReaderAt struct {
	f *fakeObjects
	r *bytes.Reader
}

func (c *countingReaderAt) Size() int64 { return c.r.Size() }

func (c *countingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	n, err := c.r.ReadAt(p, off)
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	c.f.reads++
	c.f.read += int64(n)
	return n, err
}

func (f *fakeObjects) ListResults(ctx context.Context, fn func(storage.ResultObject) error) error {
	f.mu.Lock()
	var listed []storage.ResultObject
	for k, o := range f.objects {
		if strings.HasPrefix(k, storage.ResultPrefix) {
			listed = append(listed, storage.ResultObject{Key: k, Size: int64(len(o.data)), LastModified: o.modified})
		}
	}
	f.mu.Unlock()
	slices.SortFunc(listed, func(a, b storage.ResultObject) int { return strings.Compare(a.Key, b.Key) })
	for _, o := range listed {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := fn(o); err != nil {
			return err
		}
	}
	return f.listErr
}

func (f *fakeObjects) DeleteResults(_ context.Context, keys []string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.batches = append(f.batches, len(keys))
	var failed []string
	var first error
	for _, k := range keys {
		if err := f.deleteErr[k]; err != nil {
			failed = append(failed, k)
			first = errors.Join(first, err)
			continue
		}
		delete(f.objects, k)
	}
	return failed, first
}

type fakeKey struct {
	sealed  string
	created time.Time
}

type fakeKeys struct {
	mu        sync.Mutex
	rows      map[string]fakeKey
	insertErr error
	getErr    error
	expireErr error
}

func newFakeKeys() *fakeKeys { return &fakeKeys{rows: map[string]fakeKey{}} }

func (f *fakeKeys) InsertResultKey(_ context.Context, objectKey, sealed string, created time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.insertErr != nil {
		return f.insertErr
	}
	if _, ok := f.rows[objectKey]; ok {
		return errors.New("duplicate key")
	}
	f.rows[objectKey] = fakeKey{sealed, created}
	return nil
}

func (f *fakeKeys) ResultKey(_ context.Context, objectKey string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return "", false, f.getErr
	}
	row, ok := f.rows[objectKey]
	return row.sealed, ok, nil
}

func (f *fakeKeys) DeleteResultKeys(ctx context.Context, objectKeys []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range objectKeys {
		delete(f.rows, k)
	}
	return nil
}

func (f *fakeKeys) DeleteResultKeysBefore(_ context.Context, cutoff time.Time, limit int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.expireErr != nil {
		return 0, f.expireErr
	}
	n := 0
	for k, row := range f.rows {
		if n < limit && row.created.Before(cutoff) {
			delete(f.rows, k)
			n++
		}
	}
	return n, nil
}

func testKeyring(tb testing.TB, current, previous string) *crypto.Keyring {
	tb.Helper()
	k, err := crypto.NewResultKeyring(current, previous)
	if err != nil {
		tb.Fatal(err)
	}
	return k
}

func testStore(tb testing.TB) (*Store, *fakeObjects, *fakeKeys) {
	tb.Helper()
	objects, keys := newFakeObjects(), newFakeKeys()
	return New(objects, keys, testKeyring(tb, testKeyA, "")), objects, keys
}

// pattern is n bytes that differ from block to block, so a block in the wrong
// place cannot go unnoticed.
func pattern(n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(i ^ i>>8 ^ i>>16)
	}
	return out
}

func put(tb testing.TB, s *Store, plain []byte) string {
	tb.Helper()
	key, n, err := s.Put(context.Background(), uuid.NewString(), 1, 0, bytes.NewReader(plain))
	if err != nil {
		tb.Fatalf("Put: %v", err)
	}
	if n != int64(len(plain)) {
		tb.Fatalf("Put reported %d plaintext bytes, want %d", n, len(plain))
	}
	return key
}
