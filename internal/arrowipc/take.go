package arrowipc

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

// RecordBatchSize is the number of rows in each record batch of a stored
// result, the last one aside.
const RecordBatchSize = recordBatchSize

// TakeRows writes the rows of an Arrow IPC file at the given positions to w as
// one IPC stream, in the order given (sorted views read scattered rows). Rows
// are read and written chunk rows at a time, so memory stays bounded by a
// chunk and by the record batches it touches, one at a time. A result that is
// not an IPC file (the legacy stream format) has no footer to seek by and is
// refused with ErrNotFile.
func TakeRows(w io.Writer, ra ipc.ReadAtSeeker, rows []int64, chunk int) error {
	fr, err := OpenFile(ra)
	if err != nil {
		return err
	}
	defer func() { _ = fr.Close() }()

	mem := memory.NewGoAllocator()
	sw := ipc.NewWriter(w, ipc.WithSchema(fr.Schema()), ipc.WithAllocator(mem))
	if chunk <= 0 {
		chunk = recordBatchSize
	}
	for start := 0; start < len(rows); start += chunk {
		end := min(start+chunk, len(rows))
		rec, err := takeChunk(fr, rows[start:end], mem)
		if err != nil {
			return err
		}
		err = sw.Write(rec)
		rec.Release()
		if err != nil {
			return fmt.Errorf("write rows: %w", err)
		}
	}
	if err := sw.Close(); err != nil {
		return fmt.Errorf("close arrow stream: %w", err)
	}
	return nil
}

// ErrNotFile reports a stored result that is not an Arrow IPC file.
var ErrNotFile = errors.New("stored result is not an arrow file")

// IsFile reports whether a stored result is an Arrow IPC file, as opposed to the
// legacy stream format. A failure to read it is returned.
func IsFile(ra io.ReaderAt) (bool, error) {
	magic := make([]byte, len(arrowFileMagic))
	n, err := ra.ReadAt(magic, 0)
	if err != nil && !(errors.Is(err, io.EOF) && n < len(magic)) {
		return false, fmt.Errorf("read arrow file header: %w", err)
	}
	return n == len(magic) && bytes.Equal(magic, arrowFileMagic), nil
}

// OpenFile opens a stored result as an Arrow IPC file. One in the legacy stream
// format, which has no footer to seek by, is ErrNotFile; a failure to read the
// object is not, so a transient one is not taken for an old result.
func OpenFile(ra ipc.ReadAtSeeker) (*ipc.FileReader, error) {
	file, err := IsFile(ra)
	if err != nil {
		return nil, err
	}
	if !file {
		return nil, ErrNotFile
	}
	fr, err := ipc.NewFileReader(ra)
	if err != nil {
		return nil, fmt.Errorf("open arrow file: %w", err)
	}
	return fr, nil
}

var arrowFileMagic = []byte("ARROW1")

// takeChunk reads rows in two passes: ascending by position, one record batch
// at a time, so each batch is read once and released; then the rows are put
// back in the order asked for.
func takeChunk(fr *ipc.FileReader, rows []int64, mem memory.Allocator) (arrow.RecordBatch, error) {
	n := len(rows)
	// order[g] is the position, in rows, of the g-th smallest row.
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int { return int(rows[a] - rows[b]) })

	numCols := len(fr.Schema().Fields())
	parts := make([][]arrow.Array, numCols)
	release := func(lists [][]arrow.Array) {
		for _, list := range lists {
			for _, arr := range list {
				arr.Release()
			}
		}
	}
	for g := 0; g < n; {
		batch := int(rows[order[g]] / recordBatchSize)
		next := g
		local := make([]int64, 0, n-g)
		for next < n && int(rows[order[next]]/recordBatchSize) == batch {
			local = append(local, rows[order[next]]%recordBatchSize)
			next++
		}
		rec, err := fr.RecordBatchAt(batch)
		if err != nil {
			release(parts)
			return nil, fmt.Errorf("read batch %d: %w", batch, err)
		}
		for c := range numCols {
			picked, err := gather(rec.Column(c), local, mem)
			if err != nil {
				rec.Release()
				release(parts)
				return nil, err
			}
			parts[c] = append(parts[c], picked)
		}
		rec.Release()
		g = next
	}

	// inverse[p] is where the row asked for at position p sits among the rows
	// read, which come out in ascending order.
	inverse := make([]int64, n)
	for g, p := range order {
		inverse[p] = int64(g)
	}
	cols := make([]arrow.Array, numCols)
	for c := range numCols {
		joined, err := array.Concatenate(parts[c], mem)
		if err != nil {
			release(parts)
			for _, done := range cols[:c] {
				done.Release()
			}
			return nil, fmt.Errorf("join rows: %w", err)
		}
		ordered, err := gather(joined, inverse, mem)
		joined.Release()
		if err != nil {
			release(parts)
			for _, done := range cols[:c] {
				done.Release()
			}
			return nil, err
		}
		cols[c] = ordered
	}
	release(parts)
	rec := array.NewRecordBatch(fr.Schema(), cols, int64(n))
	for _, col := range cols {
		col.Release()
	}
	return rec, nil
}

// gather returns the values of arr at idx, in that order. Runs of consecutive
// positions are copied as one slice.
func gather(arr arrow.Array, idx []int64, mem memory.Allocator) (arrow.Array, error) {
	if len(idx) == 0 {
		return array.NewSlice(arr, 0, 0), nil
	}
	var runs []arrow.Array
	defer func() {
		for _, run := range runs {
			run.Release()
		}
	}()
	first := 0
	for i := 1; i <= len(idx); i++ {
		if i == len(idx) || idx[i] != idx[i-1]+1 {
			runs = append(runs, array.NewSlice(arr, idx[first], idx[i-1]+1))
			first = i
		}
	}
	out, err := array.Concatenate(runs, mem)
	if err != nil {
		return nil, fmt.Errorf("gather rows: %w", err)
	}
	return out, nil
}
