package resultstore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/maltzsama/baleia/internal/arrowipc"
	"github.com/maltzsama/baleia/internal/storage"
)

const execution = "3d6f1c2e-0000-4000-8000-000000000001"

var objectName = regexp.MustCompile(`^query-results/` + execution + `/2/1-[0-9a-f]{32}\.arrow\.enc$`)

func TestPut_KeyAndRetries(t *testing.T) {
	t.Parallel()
	s, objects, keys := testStore(t)
	ctx := context.Background()
	var names []string
	for range 2 {
		key, _, err := s.Put(ctx, execution, 2, 1, strings.NewReader("rows"))
		if err != nil {
			t.Fatal(err)
		}
		if !objectName.MatchString(key) {
			t.Fatalf("object key %q has another layout", key)
		}
		names = append(names, key)
	}
	// A retry writes its own object under its own data key.
	if names[0] == names[1] || len(objects.keys()) != 2 || len(keys.rows) != 2 {
		t.Fatalf("attempts shared an object: %v", names)
	}
	first, err := s.keyring.Open(keys.rows[names[0]].sealed, "query-result:"+names[0])
	if err != nil || len(first) != keySize {
		t.Fatalf("sealed key: %d bytes, %v", len(first), err)
	}
	second, err := s.keyring.Open(keys.rows[names[1]].sealed, "query-result:"+names[1])
	if err != nil || bytes.Equal(first, second) {
		t.Fatalf("two objects share a data key: %v", err)
	}
	if bytes.Contains(objects.data(t, names[0]), first) {
		t.Fatal("the data key is in the object")
	}
}

func TestPut_RefusesOtherNames(t *testing.T) {
	t.Parallel()
	s, objects, keys := testStore(t)
	for _, c := range []struct {
		execution       string
		position, index int
	}{{"../audit", 0, 0}, {"", 0, 0}, {execution, -1, 0}, {execution, 0, -1}} {
		if _, _, err := s.Put(context.Background(), c.execution, c.position, c.index, strings.NewReader("x")); err == nil {
			t.Errorf("Put(%+v) succeeded", c)
		}
	}
	if len(objects.keys()) != 0 || len(keys.rows) != 0 {
		t.Error("something was written")
	}
}

func TestPut_Failures(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("the key cannot be saved", func(t *testing.T) {
		t.Parallel()
		s, objects, keys := testStore(t)
		keys.insertErr = errors.New("db down")
		key, _, err := s.Put(ctx, execution, 0, 0, strings.NewReader("rows"))
		if !errors.Is(err, keys.insertErr) || key != "" {
			t.Fatalf("Put = %q, %v", key, err)
		}
		if len(objects.keys()) != 0 {
			t.Fatal("uploaded without a saved key")
		}
	})

	t.Run("the upload fails", func(t *testing.T) {
		t.Parallel()
		s, objects, keys := testStore(t)
		objects.putErr = errors.New("bucket full")
		key, _, err := s.Put(ctx, execution, 0, 0, strings.NewReader("rows"))
		if !errors.Is(err, objects.putErr) || key != "" {
			t.Fatalf("Put = %q, %v", key, err)
		}
		if len(objects.keys()) != 0 || len(keys.rows) != 0 {
			t.Fatal("left an object or a key behind")
		}
	})

	t.Run("cancelled", func(t *testing.T) {
		t.Parallel()
		s, objects, keys := testStore(t)
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		if _, _, err := s.Put(cancelled, execution, 0, 0, strings.NewReader("rows")); !errors.Is(err, context.Canceled) {
			t.Fatalf("Put = %v", err)
		}
		// The cleanup does not run on the cancelled context.
		if len(objects.keys()) != 0 || len(keys.rows) != 0 {
			t.Fatal("left an object or a key behind")
		}
	})

	t.Run("the store stops reading early", func(t *testing.T) {
		t.Parallel()
		keys := newFakeKeys()
		s := New(lazyObjects{newFakeObjects()}, keys, testKeyring(t, testKeyA, ""))
		if _, _, err := s.Put(ctx, execution, 0, 0, strings.NewReader("rows")); err == nil {
			t.Fatal("an upload that skipped the result succeeded")
		}
		if len(keys.rows) != 0 {
			t.Fatal("left a key behind")
		}
	})
}

// lazyObjects reports success without reading what it was given.
type lazyObjects struct{ *fakeObjects }

func (lazyObjects) PutStream(context.Context, string, io.Reader, string) (int64, error) {
	return 0, nil
}

func TestOpen_Gone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, objects, keys := testStore(t)
	key := put(t, s, []byte("rows"))

	open := func() (error, error) {
		_, a := s.Open(ctx, key)
		_, b := s.OpenReaderAt(ctx, key)
		return a, b
	}

	keys.getErr = errors.New("db down")
	a, b := open()
	for _, err := range []error{a, b} {
		if !errors.Is(err, keys.getErr) || errors.Is(err, storage.ErrNotFound) {
			t.Errorf("database failure read as %v", err)
		}
	}
	keys.getErr = nil

	// The object is still there; without its key it is gone.
	row := keys.rows[key]
	delete(keys.rows, key)
	a, b = open()
	for _, err := range []error{a, b} {
		if !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("no key: %v, want storage.ErrNotFound", err)
		}
	}

	keys.rows[key] = row
	delete(objects.objects, key)
	a, b = open()
	for _, err := range []error{a, b} {
		if !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("no object: %v, want storage.ErrNotFound", err)
		}
	}
}

func TestOpen_RotatedKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, objects, keys := testStore(t)
	key := put(t, s, []byte("rows"))

	rotating := New(objects, keys, testKeyring(t, testKeyB, testKeyA))
	if got, err, _, _ := readBoth(t, rotating, key); err != nil || string(got) != "rows" {
		t.Fatalf("with the previous key: %q, %v", got, err)
	}

	rotated := New(objects, keys, testKeyring(t, testKeyB, ""))
	for _, read := range []func() error{
		func() error { _, err := rotated.Open(ctx, key); return err },
		func() error { _, err := rotated.OpenReaderAt(ctx, key); return err },
	} {
		if err := read(); !errors.Is(err, ErrKeyUnavailable) || errors.Is(err, storage.ErrNotFound) {
			t.Errorf("rotated away: %v, want ErrKeyUnavailable", err)
		}
	}
}

// TestOpen_ByName: the name alone decides how an object is read.
func TestOpen_ByName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, objects, keys := testStore(t)

	for _, legacy := range []string{
		"query-results/" + execution + "/1/0.arrow",
		"query-results/" + execution + "/result.arrow",
	} {
		// Even one that looks encrypted is served as stored.
		content := append(header(), "not sealed"...)
		objects.set(legacy, content)
		got, err, random, randErr := readBoth(t, s, legacy)
		if err != nil || randErr != nil || !bytes.Equal(got, content) || !bytes.Equal(random, content) {
			t.Errorf("legacy %q: %v %v", legacy, err, randErr)
		}
	}

	// An encrypted name is never served raw, whatever the object holds.
	raw := "query-results/" + execution + "/1/0-aa.arrow.enc"
	objects.set(raw, []byte("clear rows"))
	if _, err := s.Open(ctx, raw); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("encrypted name without a key: %v", err)
	}
	sealed := keys.rows[put(t, s, nil)].sealed
	keys.rows[raw] = fakeKey{sealed: sealed}
	if _, err := s.Open(ctx, raw); !errors.Is(err, ErrKeyUnavailable) {
		t.Errorf("another object's key: %v", err)
	}

	// Anything else is not a result.
	for _, name := range []string{"data-policies/bundles/x.tar.gz", "audit/a.arrow", "query-results/a.json", "query-results/a/b/c/d.arrow", ""} {
		objects.set(name, []byte("secret"))
		if _, err := s.Open(ctx, name); err == nil {
			t.Errorf("Open(%q) succeeded", name)
		}
		if _, err := s.OpenReaderAt(ctx, name); err == nil {
			t.Errorf("OpenReaderAt(%q) succeeded", name)
		}
	}
}

// arrowResult writes rows as the worker stores them: an Arrow file of batches
// of 8192 rows, the size arrowipc seeks by.
func arrowResult(tb testing.TB, w io.Writer, batches, rows int) {
	tb.Helper()
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "n", Type: arrow.PrimitiveTypes.Int64},
		{Name: "s", Type: arrow.BinaryTypes.String},
	}, nil)
	fw, err := arrowipc.NewFileWriter(w, schema)
	if err != nil {
		tb.Fatal(err)
	}
	b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer b.Release()
	for i := range batches {
		for j := range rows {
			b.Field(0).(*array.Int64Builder).Append(int64(i*rows + j))
			b.Field(1).(*array.StringBuilder).Append(strings.Repeat("v", 20))
		}
		rec := b.NewRecordBatch()
		if err := fw.Write(rec); err != nil {
			tb.Fatal(err)
		}
		rec.Release()
	}
	if err := fw.Close(); err != nil {
		tb.Fatal(err)
	}
}

func column(tb testing.TB, stream []byte) []int64 {
	tb.Helper()
	r, err := ipc.NewReader(bytes.NewReader(stream))
	if err != nil {
		tb.Fatal(err)
	}
	defer r.Release()
	var out []int64
	for r.Next() {
		out = append(out, r.RecordBatch().Column(0).(*array.Int64).Int64Values()...)
	}
	if r.Err() != nil {
		tb.Fatal(r.Err())
	}
	return out
}

// TestArrowFile: the slicing and taking of rows the result viewer does works on
// an encrypted file, written through a pipe as the worker writes it.
func TestArrowFile(t *testing.T) {
	t.Parallel()
	s, _, _ := testStore(t)
	pr, pw := io.Pipe()
	var file bytes.Buffer
	go func() {
		arrowResult(t, io.MultiWriter(pw, &file), 10, 8192)
		_ = pw.Close()
	}()
	key, n, err := s.Put(context.Background(), execution, 0, 0, pr)
	if err != nil {
		t.Fatal(err)
	}
	if n != int64(file.Len()) || n < 4*blockSize {
		t.Fatalf("stored %d bytes of %d", n, file.Len())
	}
	ra, err := s.OpenReaderAt(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	page, err := arrowipc.SliceRows(ra, 12_345, 3)
	if err != nil {
		t.Fatal(err)
	}
	if got := column(t, page); len(got) != 3 || got[0] != 12_345 || got[2] != 12_347 {
		t.Fatalf("SliceRows = %v", got)
	}
	var taken bytes.Buffer
	if err := arrowipc.TakeRows(&taken, ra, []int64{81_919, 0, 20_000}, 2); err != nil {
		t.Fatal(err)
	}
	if got := column(t, taken.Bytes()); len(got) != 3 || got[0] != 81_919 || got[1] != 0 || got[2] != 20_000 {
		t.Fatalf("TakeRows = %v", got)
	}
	// The sequential reader gives the whole file, which is how exports read it.
	r, err := s.Open(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	all, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(all, file.Bytes()) {
		t.Fatalf("sequential read: %d bytes, %v", len(all), err)
	}
}

// TestOpen_ChecksTheFirstBlock: what cannot be read at all fails at Open, so a
// caller has not yet answered anything with it.
func TestOpen_ChecksTheFirstBlock(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, objects, _ := testStore(t)
	for _, size := range []int{0, 10, 3 * blockSize} {
		first, second := put(t, s, pattern(size)), put(t, s, pattern(size))
		objects.set(first, objects.data(t, second))
		if _, err := s.Open(ctx, first); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%d bytes, another result's object: Open = %v, want ErrCorrupt", size, err)
		}
		r, err := s.Open(ctx, second)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := io.ReadAll(r); err != nil || !bytes.Equal(got, pattern(size)) {
			t.Errorf("%d bytes: read %d, %v", size, len(got), err)
		}
	}
}
