package resultview

import (
	"bytes"
	"cmp"
	"math"
	"strings"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
)

// sortColumn collects the sort values of the rows that stay in the view and
// compares two of them by the position they were collected in.
type sortColumn interface {
	add(arr arrow.Array, row int)
	compare(i, j int) int
}

// keyColumn is a sortColumn over values of type T. NULL is last in either
// direction.
type keyColumn[T any] struct {
	desc  bool
	read  func(arr arrow.Array, row int) T
	order func(a, b T) int
	vals  []T
	nulls []bool
}

func (k *keyColumn[T]) add(arr arrow.Array, row int) {
	if arr.IsNull(row) {
		var zero T
		k.vals = append(k.vals, zero)
		k.nulls = append(k.nulls, true)
		return
	}
	k.vals = append(k.vals, k.read(arr, row))
	k.nulls = append(k.nulls, false)
}

func (k *keyColumn[T]) compare(i, j int) int {
	switch {
	case k.nulls[i] && k.nulls[j]:
		return 0
	case k.nulls[i]:
		return 1
	case k.nulls[j]:
		return -1
	}
	c := k.order(k.vals[i], k.vals[j])
	if k.desc {
		return -c
	}
	return c
}

func newKeyColumn[T any](desc bool, read func(arrow.Array, int) T, order func(a, b T) int) sortColumn {
	return &keyColumn[T]{desc: desc, read: read, order: order}
}

// floatOrder puts NaN above every number, as PostgreSQL does.
func floatOrder(a, b float64) int {
	switch {
	case math.IsNaN(a) && math.IsNaN(b):
		return 0
	case math.IsNaN(a):
		return 1
	case math.IsNaN(b):
		return -1
	}
	return cmp.Compare(a, b)
}

// newSortColumn is the sortColumn of a column, or an error for a type with no
// order.
func newSortColumn(field arrow.Field, key SortKey) (sortColumn, error) {
	desc := key.Desc
	switch field.Type.ID() {
	case arrow.INT8, arrow.INT16, arrow.INT32, arrow.INT64, arrow.UINT8, arrow.UINT16, arrow.UINT32:
		return newKeyColumn(desc, func(arr arrow.Array, row int) int64 { return int64Reader(arr)(row) }, cmp.Compare[int64]), nil
	case arrow.UINT64:
		return newKeyColumn(desc, func(arr arrow.Array, row int) uint64 {
			if a, ok := arr.(*array.Uint64); ok {
				return a.Value(row)
			}
			return 0
		}, cmp.Compare[uint64]), nil
	case arrow.FLOAT32, arrow.FLOAT64:
		return newKeyColumn(desc, func(arr arrow.Array, row int) float64 { return float64Reader(arr)(row) }, floatOrder), nil
	case arrow.DECIMAL128:
		return newKeyColumn(desc, func(arr arrow.Array, row int) decimal128.Num {
			if a, ok := arr.(*array.Decimal128); ok {
				return a.Value(row)
			}
			return decimal128.Num{}
		}, func(a, b decimal128.Num) int { return a.Cmp(b) }), nil
	case arrow.BOOL:
		return newKeyColumn(desc, func(arr arrow.Array, row int) int {
			if a, ok := arr.(*array.Boolean); ok && a.Value(row) {
				return 1
			}
			return 0
		}, cmp.Compare[int]), nil
	case arrow.STRING, arrow.LARGE_STRING:
		// Cloned: a value of the batch would keep the whole batch in memory.
		return newKeyColumn(desc, func(arr arrow.Array, row int) string { return strings.Clone(textOf(arr)(row)) }, strings.Compare), nil
	case arrow.BINARY, arrow.LARGE_BINARY:
		return newKeyColumn(desc, func(arr arrow.Array, row int) []byte {
			switch b := arr.(type) {
			case *array.Binary:
				return bytes.Clone(b.Value(row))
			case *array.LargeBinary:
				return bytes.Clone(b.Value(row))
			}
			return nil
		}, bytes.Compare), nil
	case arrow.TIMESTAMP, arrow.DATE32, arrow.DATE64, arrow.TIME32, arrow.TIME64:
		return newKeyColumn(desc, rawInt64, cmp.Compare[int64]), nil
	default:
		return nil, specErrorf("column %q (%s) cannot be sorted", key.Column, field.Type)
	}
}

// rawInt64 is the stored integer of a date, time or timestamp, which orders as
// the moment does within one column.
func rawInt64(arr arrow.Array, row int) int64 {
	switch a := arr.(type) {
	case *array.Timestamp:
		return int64(a.Value(row))
	case *array.Date32:
		return int64(a.Value(row))
	case *array.Date64:
		return int64(a.Value(row))
	case *array.Time32:
		return int64(a.Value(row))
	case *array.Time64:
		return int64(a.Value(row))
	default:
		return 0
	}
}
