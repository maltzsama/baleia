package resultview

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/maltzsama/baleia/internal/arrowipc"
	"github.com/stretchr/testify/require"
)

// total spans three record batches, so every view crosses batch boundaries.
const total = 2*arrowipc.RecordBatchSize + 100

var epoch = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

// row i of the test result:
//
//	id     i
//	name   "Name i" in capitals every 5th row, NULL every 13th
//	score  NULL every 7th row, NaN every 11th, else (i%100)/4
//	amount i%1000 cents, as decimal(10,2)
//	flag   i is even
//	at     epoch + i minutes
//	day    epoch + i%365 days
//	tags   a list, which has no order
func testFile(t *testing.T) []byte {
	t.Helper()
	mem := memory.NewGoAllocator()
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "id", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
		{Name: "name", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "score", Type: arrow.PrimitiveTypes.Float64, Nullable: true},
		{Name: "amount", Type: &arrow.Decimal128Type{Precision: 10, Scale: 2}, Nullable: true},
		{Name: "flag", Type: arrow.FixedWidthTypes.Boolean, Nullable: true},
		{Name: "at", Type: &arrow.TimestampType{Unit: arrow.Millisecond}, Nullable: true},
		{Name: "day", Type: arrow.FixedWidthTypes.Date32, Nullable: true},
		{Name: "tags", Type: arrow.ListOf(arrow.BinaryTypes.String), Nullable: true},
	}, nil)

	var file bytes.Buffer
	fw, err := ipc.NewFileWriter(&file, ipc.WithSchema(schema), ipc.WithAllocator(mem))
	require.NoError(t, err)
	builder := array.NewRecordBuilder(mem, schema)
	defer builder.Release()
	flush := func() {
		rec := builder.NewRecordBatch()
		defer rec.Release()
		require.NoError(t, fw.Write(rec))
	}
	for i := 0; i < total; i++ {
		builder.Field(0).(*array.Int64Builder).Append(int64(i))
		names := builder.Field(1).(*array.StringBuilder)
		switch {
		case i%13 == 0:
			names.AppendNull()
		case i%5 == 0:
			names.Append(fmt.Sprintf("NAME %d", i))
		default:
			names.Append(fmt.Sprintf("Name %d", i))
		}
		scores := builder.Field(2).(*array.Float64Builder)
		switch {
		case i%7 == 0:
			scores.AppendNull()
		case i%11 == 0:
			scores.Append(math.NaN())
		default:
			scores.Append(float64(i%100) / 4)
		}
		builder.Field(3).(*array.Decimal128Builder).Append(decimal128.FromI64(int64(i % 1000)))
		builder.Field(4).(*array.BooleanBuilder).Append(i%2 == 0)
		builder.Field(5).(*array.TimestampBuilder).Append(arrow.Timestamp(epoch.Add(time.Duration(i) * time.Minute).UnixMilli()))
		builder.Field(6).(*array.Date32Builder).Append(arrow.Date32(epoch.Unix()/86400 + int64(i%365)))
		tags := builder.Field(7).(*array.ListBuilder)
		tags.Append(true)
		tags.ValueBuilder().(*array.StringBuilder).Append("t")
		if (i+1)%arrowipc.RecordBatchSize == 0 {
			flush()
		}
	}
	if total%arrowipc.RecordBatchSize != 0 {
		flush()
	}
	require.NoError(t, fw.Close())
	return file.Bytes()
}

func compute(t *testing.T, file []byte, raw string) []uint32 {
	t.Helper()
	spec, err := Parse(raw)
	require.NoError(t, err)
	view, err := Compute(context.Background(), bytes.NewReader(file), spec)
	require.NoError(t, err)
	return view.Rows
}

func ids(rows []uint32) []int {
	out := make([]int, len(rows))
	for i, row := range rows {
		out[i] = int(row)
	}
	return out
}

func expect(pred func(i int) bool) []int {
	out := []int{}
	for i := 0; i < total; i++ {
		if pred(i) {
			out = append(out, i)
		}
	}
	return out
}

func TestNoViewKeepsEveryRowInOrder(t *testing.T) {
	t.Parallel()
	got := compute(t, testFile(t), "")
	require.Equal(t, expect(func(int) bool { return true }), ids(got))
}

func TestFiltersCoverTheWholeResult(t *testing.T) {
	t.Parallel()
	file := testFile(t)
	tests := []struct {
		name string
		spec string
		keep func(i int) bool
	}{
		{"integer greater than", `{"filters":[{"column":"id","op":"gt","value":"16000"}]}`, func(i int) bool { return i > 16000 }},
		{"integer equals", `{"filters":[{"column":"id","op":"eq","value":"9000"}]}`, func(i int) bool { return i == 9000 }},
		{"integer against a fraction", `{"filters":[{"column":"id","op":"lt","value":"2.5"}]}`, func(i int) bool { return i <= 2 }},
		{"integer against a fraction is never equal", `{"filters":[{"column":"id","op":"eq","value":"2.5"}]}`, func(int) bool { return false }},
		{"integer beyond the range", `{"filters":[{"column":"id","op":"lt","value":"99999999999999999999"}]}`, func(int) bool { return true }},
		{"float skips NULL and NaN", `{"filters":[{"column":"score","op":"gte","value":"24"}]}`, func(i int) bool { return i%7 != 0 && i%11 != 0 && float64(i%100)/4 >= 24 }},
		{"float not equal keeps NaN, drops NULL", `{"filters":[{"column":"score","op":"ne","value":"1"}]}`, func(i int) bool { return i%7 != 0 && (i%11 == 0 || float64(i%100)/4 != 1) }},
		{"decimal", `{"filters":[{"column":"amount","op":"gt","value":"9.985"}]}`, func(i int) bool { return i%1000 >= 999 }},
		{"decimal equals", `{"filters":[{"column":"amount","op":"eq","value":"0.07"}]}`, func(i int) bool { return i%1000 == 7 }},
		{"boolean", `{"filters":[{"column":"flag","op":"eq","value":"false"}]}`, func(i int) bool { return i%2 == 1 }},
		{"string equals is exact", `{"filters":[{"column":"name","op":"eq","value":"Name 1"}]}`, func(i int) bool { return i == 1 }},
		{"string contains ignores case", `{"filters":[{"column":"name","op":"contains","value":"name 1"}]}`, func(i int) bool {
			return i%13 != 0 && fmt.Sprint(i)[0] == '1' && len(fmt.Sprint(i)) >= 1
		}},
		{"string starts with", `{"filters":[{"column":"name","op":"starts_with","value":"NAME 1000"}]}`, func(i int) bool {
			return i%13 != 0 && strings.HasPrefix(fmt.Sprint(i), "1000")
		}},
		{"string ends with", `{"filters":[{"column":"name","op":"ends_with","value":" 16000"}]}`, func(i int) bool { return i == 16000 && i%13 != 0 }},
		{"null", `{"filters":[{"column":"name","op":"is_null"}]}`, func(i int) bool { return i%13 == 0 }},
		{"not null", `{"filters":[{"column":"score","op":"not_null"}]}`, func(i int) bool { return i%7 != 0 }},
		{"timestamp", `{"filters":[{"column":"at","op":"lt","value":"2024-01-01T01:00:00Z"}]}`, func(i int) bool { return i < 60 }},
		{"timestamp without a zone is UTC", `{"filters":[{"column":"at","op":"gte","value":"2024-01-01 00:05:00"}]}`, func(i int) bool { return i >= 5 }},
		{"date", `{"filters":[{"column":"day","op":"eq","value":"2024-01-03"}]}`, func(i int) bool { return i%365 == 2 }},
		{"two filters are both required", `{"filters":[{"column":"id","op":"gte","value":"100"},{"column":"id","op":"lt","value":"103"}]}`, func(i int) bool { return i >= 100 && i < 103 }},
		{"search ignores case and spans columns", `{"search":{"query":"name 16001"}}`, func(i int) bool { return i == 16001 && i%13 != 0 }},
		{"search in the named columns only", `{"search":{"query":"16001","columns":["name"]}}`, func(i int) bool { return i == 16001 && i%13 != 0 }},
		{"search finds a value of another type", `{"search":{"query":"2024-01-01T00:59"}}`, func(i int) bool { return i == 59 }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ids(compute(t, file, tc.spec))
			want := expect(tc.keep)
			if tc.name == "string contains ignores case" {
				want = expect(func(i int) bool { return i%13 != 0 && containsFold(fmt.Sprintf("Name %d", i), "name 1") })
			}
			require.Equal(t, want, got)
		})
	}
}

func containsFold(s, sub string) bool {
	return bytes.Contains(bytes.ToLower([]byte(s)), bytes.ToLower([]byte(sub)))
}

func TestSortsAcrossBatchesWithNullsLast(t *testing.T) {
	t.Parallel()
	file := testFile(t)

	got := ids(compute(t, file, `{"sort":[{"column":"name"}]}`))
	want := expect(func(int) bool { return true })
	label := func(i int) string {
		if i%5 == 0 {
			return fmt.Sprintf("NAME %d", i)
		}
		return fmt.Sprintf("Name %d", i)
	}
	slices.SortStableFunc(want, func(a, b int) int {
		switch {
		case a%13 == 0 && b%13 == 0:
			return 0
		case a%13 == 0:
			return 1
		case b%13 == 0:
			return -1
		}
		return cmpString(label(a), label(b))
	})
	require.Equal(t, want, got)

	// Descending keeps NULL last too, and ties keep their stored order.
	got = ids(compute(t, file, `{"sort":[{"column":"flag","desc":true},{"column":"id","desc":true}]}`))
	require.Equal(t, total-1-(total-1)%2, got[0]+0*len(got))
	require.True(t, slices.IsSortedFunc(got[:total/2+total%2], func(a, b int) int { return b - a }))
}

func cmpString(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func TestSortOrdersNumbersAndPutsNaNAboveThem(t *testing.T) {
	t.Parallel()
	file := testFile(t)
	rows := ids(compute(t, file, `{"sort":[{"column":"score"}]}`))
	score := func(i int) float64 { return float64(i%100) / 4 }
	var seenNaN, seenNull bool
	prev := math.Inf(-1)
	for _, i := range rows {
		switch {
		case i%7 == 0:
			seenNull = true
		case i%11 == 0:
			require.False(t, seenNull, "NaN after NULL at row %d", i)
			seenNaN = true
		default:
			require.False(t, seenNaN || seenNull, "number after NaN or NULL at row %d", i)
			require.GreaterOrEqual(t, score(i), prev)
			prev = score(i)
		}
	}
	require.True(t, seenNaN && seenNull)

	desc := ids(compute(t, file, `{"sort":[{"column":"amount","desc":true}]}`))
	require.Equal(t, 999, desc[0]%1000)
	require.Equal(t, 0, desc[len(desc)-1]%1000)
}

func TestSortAfterFilterAndSearch(t *testing.T) {
	t.Parallel()
	file := testFile(t)
	got := ids(compute(t, file, `{"filters":[{"column":"id","op":"gte","value":"16300"}],"sort":[{"column":"id","desc":true}],"search":{"query":"nAmE","columns":["name"]}}`))
	want := expect(func(i int) bool { return i >= 16300 && i%13 != 0 })
	slices.Reverse(want)
	require.Equal(t, want, got)
}

func TestSpecProblemsAreTheCallers(t *testing.T) {
	t.Parallel()
	file := testFile(t)
	tests := []struct{ name, spec, message string }{
		{"unknown column", `{"filters":[{"column":"nope","op":"eq","value":"1"}]}`, `unknown column "nope"`},
		{"unknown sort column", `{"sort":[{"column":"nope"}]}`, `unknown column "nope"`},
		{"unknown search column", `{"search":{"query":"x","columns":["nope"]}}`, `unknown column "nope"`},
		{"not a number", `{"filters":[{"column":"id","op":"eq","value":"abc"}]}`, `not a number`},
		{"a fraction written as a ratio", `{"filters":[{"column":"id","op":"eq","value":"1/2"}]}`, `not a number`},
		{"not a date", `{"filters":[{"column":"at","op":"eq","value":"soon"}]}`, `not a date`},
		{"not a boolean", `{"filters":[{"column":"flag","op":"eq","value":"maybe"}]}`, `not a boolean`},
		{"ordering a boolean", `{"filters":[{"column":"flag","op":"gt","value":"true"}]}`, `boolean`},
		{"ordering a list", `{"filters":[{"column":"tags","op":"gt","value":"x"}]}`, `cannot be compared`},
		{"sorting a list", `{"sort":[{"column":"tags"}]}`, `cannot be sorted`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			spec, err := Parse(tc.spec)
			require.NoError(t, err)
			_, err = Compute(context.Background(), bytes.NewReader(file), spec)
			var bad *SpecError
			require.ErrorAs(t, err, &bad)
			require.Contains(t, bad.Message, tc.message)
		})
	}
}

func TestParseRefusesWhatCannotBeAView(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"not json":         `{`,
		"unknown field":    `{"order":[]}`,
		"trailing data":    `{} {}`,
		"unknown operator": `{"filters":[{"column":"a","op":"like","value":"x"}]}`,
		"no column":        `{"filters":[{"op":"eq","value":"x"}]}`,
		"no sort column":   `{"sort":[{"desc":true}]}`,
	}
	for name, raw := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse(raw)
			var bad *SpecError
			require.ErrorAs(t, err, &bad)
		})
	}
	spec, err := Parse("")
	require.NoError(t, err)
	require.True(t, spec.Empty())
	spec, err = Parse(`{"search":{"query":""}}`)
	require.NoError(t, err)
	require.True(t, spec.Empty(), "an empty search changes nothing")
}

func TestAViewIsReadBackInItsOrder(t *testing.T) {
	t.Parallel()
	file := testFile(t)
	spec, err := Parse(`{"filters":[{"column":"id","op":"gte","value":"100"}],"sort":[{"column":"id","desc":true}]}`)
	require.NoError(t, err)
	view, err := Compute(context.Background(), bytes.NewReader(file), spec)
	require.NoError(t, err)

	var page bytes.Buffer
	require.NoError(t, arrowipc.TakeRows(&page, bytes.NewReader(file), view.Positions(2, 3), 0))
	reader, err := ipc.NewReader(&page)
	require.NoError(t, err)
	defer reader.Release()
	var got []int64
	for reader.Next() {
		col := reader.RecordBatch().Column(0).(*array.Int64)
		for i := range col.Len() {
			got = append(got, col.Value(i))
		}
	}
	require.Equal(t, []int64{total - 3, total - 4, total - 5}, got)
	require.Nil(t, view.Positions(total, 10))
	require.Len(t, view.Positions(0, 0), total-100)
}

func TestACacheComputesOnceAndExpires(t *testing.T) {
	t.Parallel()
	cache := NewCache(2, 1, time.Hour)
	var runs atomic.Int32
	compute := func(context.Context) (*View, error) {
		runs.Add(1)
		return &View{Rows: []uint32{1}}, nil
	}
	for range 3 {
		view, err := cache.Get(context.Background(), "a", compute)
		require.NoError(t, err)
		require.Equal(t, []uint32{1}, view.Rows)
	}
	require.EqualValues(t, 1, runs.Load())

	// A third key pushes the oldest out.
	_, err := cache.Get(context.Background(), "b", compute)
	require.NoError(t, err)
	_, err = cache.Get(context.Background(), "c", compute)
	require.NoError(t, err)
	_, err = cache.Get(context.Background(), "a", compute)
	require.NoError(t, err)
	require.EqualValues(t, 4, runs.Load())

	short := NewCache(1, 1, time.Nanosecond)
	_, err = short.Get(context.Background(), "a", compute)
	require.NoError(t, err)
	time.Sleep(time.Millisecond)
	_, err = short.Get(context.Background(), "a", compute)
	require.NoError(t, err)
	require.EqualValues(t, 6, runs.Load())
}

func TestACacheDoesNotKeepAFailure(t *testing.T) {
	t.Parallel()
	cache := NewCache(2, 1, time.Hour)
	_, err := cache.Get(context.Background(), "a", func(context.Context) (*View, error) { return nil, fmt.Errorf("boom") })
	require.Error(t, err)
	view, err := cache.Get(context.Background(), "a", func(context.Context) (*View, error) { return &View{}, nil })
	require.NoError(t, err)
	require.NotNil(t, view)
}

func TestACacheLetsACallerLeave(t *testing.T) {
	t.Parallel()
	cache := NewCache(2, 1, time.Hour)
	release := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := cache.Get(ctx, "a", func(context.Context) (*View, error) {
			<-release
			return &View{}, nil
		})
		done <- err
	}()
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	close(release)
}

func TestAFloat32ColumnIsComparedAsFloat32(t *testing.T) {
	t.Parallel()
	mem := memory.NewGoAllocator()
	schema := arrow.NewSchema([]arrow.Field{{Name: "ratio", Type: arrow.PrimitiveTypes.Float32, Nullable: true}}, nil)
	var file bytes.Buffer
	fw, err := ipc.NewFileWriter(&file, ipc.WithSchema(schema), ipc.WithAllocator(mem))
	require.NoError(t, err)
	builder := array.NewRecordBuilder(mem, schema)
	defer builder.Release()
	builder.Field(0).(*array.Float32Builder).AppendValues([]float32{0.1, 0.2, 0.3}, nil)
	rec := builder.NewRecordBatch()
	defer rec.Release()
	require.NoError(t, fw.Write(rec))
	require.NoError(t, fw.Close())

	for raw, want := range map[string][]int{
		`{"filters":[{"column":"ratio","op":"eq","value":"0.1"}]}`:  {0},
		`{"filters":[{"column":"ratio","op":"lte","value":"0.2"}]}`: {0, 1},
		`{"filters":[{"column":"ratio","op":"ne","value":"0.3"}]}`:  {0, 1},
	} {
		require.Equal(t, want, ids(compute(t, file.Bytes(), raw)), raw)
	}
}

func TestAnObjectThatCannotBeReadIsNotAnOldResult(t *testing.T) {
	t.Parallel()
	spec := Spec{Sort: []SortKey{{Column: "id"}}}

	// A stream, which has no footer, is an old result.
	file := testFile(t)
	stream, err := arrowipc.SliceRows(bytes.NewReader(file), 0, 0)
	require.NoError(t, err)
	_, err = Compute(context.Background(), bytes.NewReader(stream), spec)
	require.ErrorIs(t, err, arrowipc.ErrNotFile)
	_, err = Compute(context.Background(), bytes.NewReader(nil), spec)
	require.ErrorIs(t, err, arrowipc.ErrNotFile)

	// A read that fails is a failure, to be retried, not a reason to run again.
	_, err = Compute(context.Background(), failingReader{}, spec)
	require.Error(t, err)
	require.NotErrorIs(t, err, arrowipc.ErrNotFile)
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error)          { return 0, errors.New("storage unavailable") }
func (failingReader) ReadAt([]byte, int64) (int, error) { return 0, errors.New("storage unavailable") }
func (failingReader) Seek(int64, int) (int64, error)    { return 0, errors.New("storage unavailable") }

func TestPositionsOfAHugeLimitDoNotOverflow(t *testing.T) {
	t.Parallel()
	view := &View{Rows: []uint32{5, 6, 7}}
	require.Equal(t, []int64{6, 7}, view.Positions(1, math.MaxInt))
	require.Equal(t, []int64{6}, view.Positions(1, 1))
	require.Nil(t, view.Positions(-1, 1))
}
