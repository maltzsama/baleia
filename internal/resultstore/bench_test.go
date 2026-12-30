package resultstore

import (
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/maltzsama/baleia/internal/arrowipc"
)

const benchSize = 32 << 20

// drainObjects takes an upload without keeping it, so BenchmarkPut measures the
// store and not the fake bucket.
type drainObjects struct{ *fakeObjects }

func (drainObjects) PutStream(_ context.Context, _ string, r io.Reader, _ string) (int64, error) {
	return io.Copy(io.Discard, r)
}

func BenchmarkPut(b *testing.B) {
	keys := newFakeKeys()
	s := New(drainObjects{newFakeObjects()}, keys, testKeyring(b, testKeyA, ""))
	plain := pattern(benchSize)
	b.SetBytes(benchSize)
	b.ReportAllocs()
	for b.Loop() {
		delete(keys.rows, put(b, s, plain))
	}
}

func BenchmarkOpen(b *testing.B) {
	s, _, _ := testStore(b)
	key := put(b, s, pattern(benchSize))
	b.SetBytes(benchSize)
	b.ReportAllocs()
	for b.Loop() {
		r, err := s.Open(context.Background(), key)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := io.Copy(io.Discard, r); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkPage reads one page of 100 rows from the middle of a stored Arrow
// file of 50 batches, and reports the ranged reads and bytes it costs, beside
// the same page of the file stored in the clear.
func BenchmarkPage(b *testing.B) {
	s, objects, _ := testStore(b)
	var file bytes.Buffer
	arrowResult(b, &file, 50, 8192)
	encrypted := put(b, s, file.Bytes())
	legacy := "query-results/" + execution + "/0/0.arrow"
	objects.set(legacy, file.Bytes())

	for name, key := range map[string]string{"encrypted": encrypted, "clear": legacy} {
		b.Run(name, func(b *testing.B) {
			objects.reads, objects.read = 0, 0
			b.ReportAllocs()
			for b.Loop() {
				ra, err := s.OpenReaderAt(context.Background(), key)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := arrowipc.SliceRows(ra, 100_500, 100); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(objects.reads)/float64(b.N), "reads/page")
			b.ReportMetric(float64(objects.read)/float64(b.N), "bytes-read/page")
			b.ReportMetric(float64(file.Len()), "file-bytes")
		})
	}
}
