package resultview

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/maltzsama/baleia/internal/arrowipc"
)

// View is the rows of a stored result that a Spec shows, as their positions in
// the stored result, in the order shown.
type View struct {
	Rows []uint32
}

// plan is a Spec checked against the columns of one result.
type plan struct {
	filters []planFilter
	search  *planSearch
	sorts   []planSort
}

type planFilter struct {
	column int
	bind   binder
}

type planSearch struct {
	needle  string
	columns []int
}

type planSort struct {
	column int
	values sortColumn
}

// columnIndex finds a column by name; with duplicate names the first wins.
func columnIndex(schema *arrow.Schema, name string) (int, error) {
	idx := schema.FieldIndices(name)
	if len(idx) == 0 {
		return 0, specErrorf("unknown column %q", name)
	}
	return idx[0], nil
}

func compile(schema *arrow.Schema, spec Spec) (*plan, error) {
	p := &plan{}
	for _, f := range spec.Filters {
		column, err := columnIndex(schema, f.Column)
		if err != nil {
			return nil, err
		}
		bind, err := compileFilter(schema.Field(column), f)
		if err != nil {
			return nil, err
		}
		p.filters = append(p.filters, planFilter{column: column, bind: bind})
	}
	if spec.Search != nil {
		search := &planSearch{needle: strings.ToLower(spec.Search.Query)}
		if len(spec.Search.Columns) == 0 {
			for i := range schema.Fields() {
				search.columns = append(search.columns, i)
			}
		}
		for _, name := range spec.Search.Columns {
			column, err := columnIndex(schema, name)
			if err != nil {
				return nil, err
			}
			search.columns = append(search.columns, column)
		}
		p.search = search
	}
	for _, key := range spec.Sort {
		column, err := columnIndex(schema, key.Column)
		if err != nil {
			return nil, err
		}
		values, err := newSortColumn(schema.Field(column), key)
		if err != nil {
			return nil, err
		}
		p.sorts = append(p.sorts, planSort{column: column, values: values})
	}
	return p, nil
}

// matcher binds the plan's tests to one record batch.
func (p *plan) matcher(rec arrow.RecordBatch) rowTest {
	tests := make([]rowTest, 0, len(p.filters)+1)
	for _, f := range p.filters {
		tests = append(tests, f.bind(rec.Column(f.column)))
	}
	if p.search != nil {
		type reader struct {
			arr  arrow.Array
			text func(int) string
		}
		readers := make([]reader, len(p.search.columns))
		for i, column := range p.search.columns {
			arr := rec.Column(column)
			readers[i] = reader{arr: arr, text: textOf(arr)}
		}
		needle := p.search.needle
		tests = append(tests, func(row int) bool {
			for _, r := range readers {
				if r.arr.IsValid(row) && strings.Contains(strings.ToLower(r.text(row)), needle) {
					return true
				}
			}
			return false
		})
	}
	return func(row int) bool {
		for _, test := range tests {
			if !test(row) {
				return false
			}
		}
		return true
	}
}

// Compute reads the whole stored result, an Arrow IPC file, and returns what
// the view shows of it. A problem with the view itself is a *SpecError; a
// result that is not an IPC file is arrowipc.ErrNotFile.
func Compute(ctx context.Context, ra ipc.ReadAtSeeker, spec Spec) (*View, error) {
	fr, err := arrowipc.OpenFile(ra)
	if err != nil {
		return nil, err
	}
	defer func() { _ = fr.Close() }()
	p, err := compile(fr.Schema(), spec)
	if err != nil {
		return nil, err
	}

	var rows []uint32
	base := int64(0)
	for batch := range fr.NumRecords() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rec, err := fr.RecordBatchAt(batch)
		if err != nil {
			return nil, fmt.Errorf("read batch %d: %w", batch, err)
		}
		if batch < fr.NumRecords()-1 && rec.NumRows() != arrowipc.RecordBatchSize {
			rec.Release()
			return nil, fmt.Errorf("batch %d holds %d rows, want %d", batch, rec.NumRows(), arrowipc.RecordBatchSize)
		}
		if base+rec.NumRows() > math.MaxUint32 {
			rec.Release()
			return nil, specErrorf("the result has too many rows to sort or filter")
		}
		match := p.matcher(rec)
		for row := 0; row < int(rec.NumRows()); row++ {
			if !match(row) {
				continue
			}
			rows = append(rows, uint32(base)+uint32(row))
			for _, s := range p.sorts {
				s.values.add(rec.Column(s.column), row)
			}
		}
		base += rec.NumRows()
		rec.Release()
	}

	if len(p.sorts) > 0 {
		order := make([]int, len(rows))
		for i := range order {
			order[i] = i
		}
		// Stable, so rows that tie keep the order they were stored in.
		slices.SortStableFunc(order, func(a, b int) int {
			for _, s := range p.sorts {
				if c := s.values.compare(a, b); c != 0 {
					return c
				}
			}
			return 0
		})
		sorted := make([]uint32, len(rows))
		for i, at := range order {
			sorted[i] = rows[at]
		}
		rows = sorted
	}
	return &View{Rows: rows}, nil
}

// Positions is a page of the view as the int64 positions arrowipc.TakeRows
// reads: rows [offset, offset+limit), all of them when limit is not positive.
func (v *View) Positions(offset, limit int) []int64 {
	if offset < 0 || offset >= len(v.Rows) {
		return nil
	}
	end := len(v.Rows)
	// Compared by what is left, so a huge limit cannot overflow the sum.
	if limit > 0 && limit < end-offset {
		end = offset + limit
	}
	out := make([]int64, end-offset)
	for i, row := range v.Rows[offset:end] {
		out[i] = int64(row)
	}
	return out
}
