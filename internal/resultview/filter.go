package resultview

import (
	"cmp"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
)

// class is how a column's values are compared.
type class int

const (
	classOther class = iota
	classInt
	classUint
	classFloat
	classDecimal
	classBool
	classString
	classTime
)

func classOf(dt arrow.DataType) class {
	switch dt.ID() {
	case arrow.INT8, arrow.INT16, arrow.INT32, arrow.INT64, arrow.UINT8, arrow.UINT16, arrow.UINT32:
		return classInt
	case arrow.UINT64:
		return classUint
	case arrow.FLOAT32, arrow.FLOAT64:
		return classFloat
	case arrow.DECIMAL128:
		return classDecimal
	case arrow.BOOL:
		return classBool
	case arrow.STRING, arrow.LARGE_STRING:
		return classString
	case arrow.TIMESTAMP, arrow.DATE32, arrow.DATE64:
		return classTime
	default:
		return classOther
	}
}

// rowTest decides one row of the batch it was bound to.
type rowTest func(row int) bool

// binder binds a test to one batch's column.
type binder func(arr arrow.Array) rowTest

func isOrdering(op string) bool {
	switch op {
	case OpLt, OpLte, OpGt, OpGte:
		return true
	}
	return false
}

// holds turns a three-way comparison into the answer of an operator.
func holds(op string, c int) bool {
	switch op {
	case OpEq:
		return c == 0
	case OpNe:
		return c != 0
	case OpLt:
		return c < 0
	case OpLte:
		return c <= 0
	case OpGt:
		return c > 0
	default:
		return c >= 0
	}
}

// compileFilter checks a filter against its column and returns its test.
func compileFilter(field arrow.Field, f Filter) (binder, error) {
	switch f.Op {
	case OpIsNull:
		return func(arr arrow.Array) rowTest { return arr.IsNull }, nil
	case OpNotNull:
		return func(arr arrow.Array) rowTest { return arr.IsValid }, nil
	case OpContains, OpStartsWith, OpEndsWith:
		return compileText(f), nil
	}
	kind := classOf(field.Type)
	if kind == classBool && isOrdering(f.Op) {
		return nil, specErrorf("column %q is boolean: use equals or not equals", f.Column)
	}
	if kind == classOther && isOrdering(f.Op) {
		return nil, specErrorf("column %q (%s) cannot be compared with greater or less than", f.Column, field.Type)
	}
	switch kind {
	case classInt, classUint, classFloat, classDecimal:
		return compileNumber(field, f, kind)
	case classBool:
		want, err := strconv.ParseBool(strings.TrimSpace(f.Value))
		if err != nil {
			return nil, specErrorf("%q is not a boolean (true or false)", f.Value)
		}
		return func(arr arrow.Array) rowTest {
			values, ok := arr.(*array.Boolean)
			if !ok {
				return func(int) bool { return false }
			}
			return func(row int) bool {
				return arr.IsValid(row) && holds(f.Op, boolCmp(values.Value(row), want))
			}
		}, nil
	case classString:
		return func(arr arrow.Array) rowTest {
			text := textOf(arr)
			return func(row int) bool {
				return arr.IsValid(row) && holds(f.Op, strings.Compare(text(row), f.Value))
			}
		}, nil
	case classTime:
		target, err := parseTime(f.Value)
		if err != nil {
			return nil, err
		}
		return func(arr arrow.Array) rowTest {
			at := timeOf(arr)
			return func(row int) bool {
				return arr.IsValid(row) && holds(f.Op, at(row).Compare(target))
			}
		}, nil
	default:
		// Equality on what has no order (binary, nested, ...) is on its text.
		return func(arr arrow.Array) rowTest {
			text := textOf(arr)
			return func(row int) bool {
				return arr.IsValid(row) && holds(f.Op, strings.Compare(text(row), f.Value))
			}
		}, nil
	}
}

func boolCmp(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	default:
		return 1
	}
}

// compileText is contains, starts_with and ends_with: on the text of any
// column, ignoring case.
func compileText(f Filter) binder {
	needle := strings.ToLower(f.Value)
	return func(arr arrow.Array) rowTest {
		text := textOf(arr)
		return func(row int) bool {
			if arr.IsNull(row) {
				return false
			}
			s := strings.ToLower(text(row))
			switch f.Op {
			case OpContains:
				return strings.Contains(s, needle)
			case OpStartsWith:
				return strings.HasPrefix(s, needle)
			default:
				return strings.HasSuffix(s, needle)
			}
		}
	}
}

// textOf reads a column's values as text, the way an export writes them.
func textOf(arr arrow.Array) func(int) string {
	switch a := arr.(type) {
	case *array.String:
		return a.Value
	case *array.LargeString:
		return a.Value
	default:
		return arr.ValueStr
	}
}

func timeOf(arr arrow.Array) func(int) time.Time {
	switch a := arr.(type) {
	case *array.Timestamp:
		unit := arrow.Millisecond
		if typ, ok := a.DataType().(*arrow.TimestampType); ok {
			unit = typ.Unit
		}
		return func(row int) time.Time { return a.Value(row).ToTime(unit).UTC() }
	case *array.Date32:
		return func(row int) time.Time { return a.Value(row).ToTime() }
	case *array.Date64:
		return func(row int) time.Time { return a.Value(row).ToTime() }
	default:
		return func(int) time.Time { return time.Time{} }
	}
}

var timeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15:04:05.999999999",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02",
}

// parseTime reads a date or a timestamp; one without a zone is UTC.
func parseTime(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	for _, layout := range timeLayouts {
		if t, err := time.Parse(layout, value); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, specErrorf("%q is not a date or timestamp (use 2006-01-02 or 2006-01-02T15:04:05Z)", value)
}

// parseNumber reads a decimal number exactly, so nothing is lost to a float.
func parseNumber(value string) (*big.Rat, error) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > maxNumberChars || strings.ContainsAny(value, "/") {
		return nil, specErrorf("%q is not a number", value)
	}
	r, ok := new(big.Rat).SetString(value)
	if !ok {
		return nil, specErrorf("%q is not a number", value)
	}
	return r, nil
}

func compileNumber(field arrow.Field, f Filter, kind class) (binder, error) {
	target, err := parseNumber(f.Value)
	if err != nil {
		return nil, err
	}
	switch kind {
	case classInt:
		compare := compareInt64To(target)
		return func(arr arrow.Array) rowTest {
			read := int64Reader(arr)
			return func(row int) bool { return arr.IsValid(row) && holds(f.Op, compare(read(row))) }
		}, nil
	case classUint:
		compare := compareInt64To(target)
		return func(arr arrow.Array) rowTest {
			values, ok := arr.(*array.Uint64)
			if !ok {
				return func(int) bool { return false }
			}
			return func(row int) bool {
				if arr.IsNull(row) {
					return false
				}
				v := values.Value(row)
				if v <= math.MaxInt64 {
					return holds(f.Op, compare(int64(v)))
				}
				big := new(big.Rat).SetInt(new(big.Int).SetUint64(v))
				return holds(f.Op, big.Cmp(target))
			}
		}, nil
	case classFloat:
		want, _ := target.Float64()
		if field.Type.ID() == arrow.FLOAT32 {
			// A stored float32 is widened to float64, so the literal is
			// rounded to float32 first: 0.1 must equal the stored 0.1.
			want = float64(float32(want))
		}
		return func(arr arrow.Array) rowTest {
			read := float64Reader(arr)
			return func(row int) bool {
				if arr.IsNull(row) {
					return false
				}
				v := read(row)
				if math.IsNaN(v) {
					// NaN is neither less nor greater than anything.
					return f.Op == OpNe
				}
				return holds(f.Op, cmp.Compare(v, want))
			}
		}, nil
	default:
		typ, ok := field.Type.(*arrow.Decimal128Type)
		if !ok {
			return nil, specErrorf("column %q is not a decimal", f.Column)
		}
		compare := compareDecimalTo(target, typ.Scale)
		return func(arr arrow.Array) rowTest {
			values, ok := arr.(*array.Decimal128)
			if !ok {
				return func(int) bool { return false }
			}
			return func(row int) bool { return arr.IsValid(row) && holds(f.Op, compare(values.Value(row))) }
		}, nil
	}
}

func int64Reader(arr arrow.Array) func(int) int64 {
	switch a := arr.(type) {
	case *array.Int8:
		return func(row int) int64 { return int64(a.Value(row)) }
	case *array.Int16:
		return func(row int) int64 { return int64(a.Value(row)) }
	case *array.Int32:
		return func(row int) int64 { return int64(a.Value(row)) }
	case *array.Int64:
		return a.Value
	case *array.Uint8:
		return func(row int) int64 { return int64(a.Value(row)) }
	case *array.Uint16:
		return func(row int) int64 { return int64(a.Value(row)) }
	case *array.Uint32:
		return func(row int) int64 { return int64(a.Value(row)) }
	default:
		return func(int) int64 { return 0 }
	}
}

func float64Reader(arr arrow.Array) func(int) float64 {
	switch a := arr.(type) {
	case *array.Float32:
		return func(row int) float64 { return float64(a.Value(row)) }
	case *array.Float64:
		return a.Value
	default:
		return func(int) float64 { return 0 }
	}
}

// compareInt64To compares an integer with a number that may be fractional or
// beyond the range of int64: the result is what comparing exactly would say.
func compareInt64To(target *big.Rat) func(int64) int {
	if target.IsInt() && target.Num().IsInt64() {
		n := target.Num().Int64()
		return func(v int64) int { return cmp.Compare(v, n) }
	}
	floor := new(big.Int).Div(target.Num(), target.Denom())
	if !floor.IsInt64() {
		if target.Sign() > 0 {
			return func(int64) int { return -1 }
		}
		return func(int64) int { return 1 }
	}
	n := floor.Int64()
	fractional := !target.IsInt()
	return func(v int64) int {
		c := cmp.Compare(v, n)
		if c == 0 && fractional {
			return -1
		}
		return c
	}
}

// compareDecimalTo is compareInt64To for a decimal with the given scale.
func compareDecimalTo(target *big.Rat, scale int32) func(decimal128.Num) int {
	scaled := new(big.Rat).Mul(target, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale)), nil)))
	floor := new(big.Int).Div(scaled.Num(), scaled.Denom())
	if floor.BitLen() > 126 {
		if scaled.Sign() > 0 {
			return func(decimal128.Num) int { return -1 }
		}
		return func(decimal128.Num) int { return 1 }
	}
	n := decimal128.FromBigInt(floor)
	fractional := !scaled.IsInt()
	return func(v decimal128.Num) int {
		c := v.Cmp(n)
		if c == 0 && fractional {
			return -1
		}
		return c
	}
}
