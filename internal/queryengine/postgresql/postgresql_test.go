package postgresql

import (
	"math/big"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/queryengine"
)

func bigInt(s string) *big.Int {
	n, ok := new(big.Int).SetString(s, 10)
	if !ok {
		panic("bad int " + s)
	}
	return n
}

func TestArrowType(t *testing.T) {
	t.Parallel()
	numeric := func(p, s int32) int32 { return 4 + (p << 16) + s }
	cases := []struct {
		name   string
		oid    uint32
		typmod int32
		want   arrow.DataType
	}{
		{"bool", oidBool, -1, arrow.FixedWidthTypes.Boolean},
		{"int2", oidInt2, -1, arrow.PrimitiveTypes.Int16},
		{"int4", oidInt4, -1, arrow.PrimitiveTypes.Int32},
		{"int8", oidInt8, -1, arrow.PrimitiveTypes.Int64},
		{"float4", oidFloat4, -1, arrow.PrimitiveTypes.Float32},
		{"float8", oidFloat8, -1, arrow.PrimitiveTypes.Float64},
		{"text", oidText, -1, arrow.BinaryTypes.String},
		{"varchar", oidVarchar, 14, arrow.BinaryTypes.String},
		{"uuid", oidUUID, -1, arrow.BinaryTypes.String},
		{"json", oidJSON, -1, arrow.BinaryTypes.String},
		{"jsonb", oidJSONB, -1, arrow.BinaryTypes.String},
		{"bytea", oidBytea, -1, arrow.BinaryTypes.Binary},
		{"date", oidDate, -1, arrow.FixedWidthTypes.Date32},
		{"timestamp", oidTimestamp, -1, &arrow.TimestampType{Unit: arrow.Microsecond}},
		{"timestamptz", oidTimestamptz, -1, &arrow.TimestampType{Unit: arrow.Microsecond, TimeZone: "UTC"}},
		{"time", oidTime, -1, &arrow.Time64Type{Unit: arrow.Microsecond}},
		{"interval", oidInterval, -1, arrow.BinaryTypes.String},
		{"numeric(38,10)", oidNumeric, numeric(38, 10), &arrow.Decimal128Type{Precision: 38, Scale: 10}},
		{"numeric(10,2)", oidNumeric, numeric(10, 2), &arrow.Decimal128Type{Precision: 10, Scale: 2}},
		{"numeric unconstrained", oidNumeric, -1, arrow.BinaryTypes.String},
		{"unknown", 999999, -1, arrow.BinaryTypes.String},
	}
	for _, c := range cases {
		got, _, _ := arrowType(c.oid, c.typmod)
		if !arrow.TypeEqual(got, c.want) {
			t.Errorf("%s: arrowType = %s, want %s", c.name, got, c.want)
		}
	}
}

func TestNumericPrecScale(t *testing.T) {
	t.Parallel()
	if p, s, ok := numericPrecScale(4 + (38 << 16) + 10); !ok || p != 38 || s != 10 {
		t.Errorf("numeric(38,10): p=%d s=%d ok=%v", p, s, ok)
	}
	if _, _, ok := numericPrecScale(-1); ok {
		t.Error("unconstrained numeric decoded a precision")
	}
}

func TestNumericString(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		n    db.Numeric
		want string
	}{
		{"scale", db.Numeric{Int: bigInt("1234"), Exp: -2, Valid: true}, "12.34"},
		{"integer", db.Numeric{Int: bigInt("42"), Exp: 0, Valid: true}, "42"},
		{"padding", db.Numeric{Int: bigInt("5"), Exp: -3, Valid: true}, "0.005"},
		{"expand", db.Numeric{Int: bigInt("7"), Exp: 2, Valid: true}, "700"},
		{"negative", db.Numeric{Int: bigInt("-1234"), Exp: -2, Valid: true}, "-12.34"},
		{"unconstrained", db.Numeric{Int: bigInt("12345678901234567890123456789"), Exp: -9, Valid: true}, "12345678901234567890.123456789"},
	}
	for _, c := range cases {
		if got := numericString(c.n); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestFormatUUID(t *testing.T) {
	t.Parallel()
	var b [16]byte
	for i := range b {
		b[i] = byte(i)
	}
	if got := formatUUID(b); got != "00010203-0405-0607-0809-0a0b0c0d0e0f" {
		t.Errorf("formatUUID = %q", got)
	}
}

func TestIsoInterval(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		i    db.Interval
		want string
	}{
		{"day hour", db.Interval{Months: 0, Days: 1, Microseconds: 7200000000, Valid: true}, "P1DT2H"},
		{"minute second", db.Interval{Microseconds: 90000000, Valid: true}, "PT1M30S"},
		{"month", db.Interval{Months: 2, Valid: true}, "P2M"},
	}
	for _, c := range cases {
		if got := isoInterval(c.i); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSQLState(t *testing.T) {
	t.Parallel()
	cases := map[string]queryengine.ErrorCode{
		"42601": queryengine.CodeSyntax,
		"42804": queryengine.CodeSyntax,
		"42P01": queryengine.CodeNotFound,
		"42703": queryengine.CodeNotFound,
		"3D000": queryengine.CodeNotFound,
		"42501": queryengine.CodePermission,
		"25006": queryengine.CodePermission,
		"57014": queryengine.CodeCancelled,
		"40001": queryengine.CodeConflict,
		"53300": queryengine.CodeResource,
		"08006": queryengine.CodeUnavailable,
		"XX000": queryengine.CodeInternal,
	}
	for code, want := range cases {
		if got := sqlState(code); got != want {
			t.Errorf("%s: %s, want %s", code, got, want)
		}
	}
}

func TestApplicationName(t *testing.T) {
	t.Parallel()
	if got := applicationName(queryengine.Tags{}); got != "baleia" {
		t.Errorf("no tags: %q", got)
	}
	if got := applicationName(queryengine.Tags{Source: "editor", ExecutionID: "e1"}); got != "baleia:editor:e1" {
		t.Errorf("tags: %q", got)
	}
	if got := applicationName(queryengine.Tags{Source: "editor", Class: queryengine.ClassHeavy, ExecutionID: "e1"}); got != "baleia:editor:class=heavy:e1" {
		t.Errorf("class tags: %q", got)
	}
	long := applicationName(queryengine.Tags{Source: "editor", ExecutionID: string(make([]byte, 200))})
	if len(long) > 63 {
		t.Errorf("application name not truncated: %d bytes", len(long))
	}
}

func TestBackendPID(t *testing.T) {
	t.Parallel()
	if _, err := backendPID(queryengine.QueryHandle{}); err == nil {
		t.Error("a handle without backend_pid did not fail")
	}
	pid, err := backendPID(queryengine.QueryHandle{Extra: map[string]string{"backend_pid": "4242"}})
	if err != nil || pid != 4242 {
		t.Errorf("pid=%d err=%v", pid, err)
	}
}

// PostgreSQL counts the error position in the text it received, which starts
// with the comment Baleia adds; the position reported is in the statement the
// user wrote (#1204).
func TestMapStatementErrorPosition(t *testing.T) {
	t.Parallel()
	original := "SELECT 1,\n  regionn FROM t"
	tagged := queryengine.TagStatement(original, "tag")
	prefix := len(tagged) - len(original)

	pgErr := func(position int32) error {
		return &pgconn.PgError{Code: "42703", Message: "column \"regionn\" does not exist", Position: position}
	}
	t.Run("past the tag", func(t *testing.T) {
		t.Parallel()
		// "regionn" starts at column 3 of line 2: character 13 of the original.
		line, column, ok := queryengine.PositionOf(mapStatementError(pgErr(int32(prefix+13)), original, tagged))
		if !ok || line != 2 || column != 3 {
			t.Errorf("position = %d:%d ok=%v, want 2:3", line, column, ok)
		}
	})
	t.Run("inside the tag is no position", func(t *testing.T) {
		t.Parallel()
		if _, _, ok := queryengine.PositionOf(mapStatementError(pgErr(5), original, tagged)); ok {
			t.Error("a position inside Baleia's own comment must not be reported")
		}
	})
	t.Run("an error without one", func(t *testing.T) {
		t.Parallel()
		err := mapStatementError(&pgconn.PgError{Code: "42P01", Message: "m"}, original, tagged)
		if _, _, ok := queryengine.PositionOf(err); ok {
			t.Error("no position was reported")
		}
		if got := queryengine.CodeOf(err); got != queryengine.CodeNotFound {
			t.Errorf("code = %s, want %s", got, queryengine.CodeNotFound)
		}
	})
}

// failingRows is a result that opens fine and fails while the rows arrive, which
// is how PostgreSQL reports a statement it validates only as it runs.
type failingRows struct {
	pgx.Rows
	err error
}

func (r failingRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r failingRows) Next() bool                                   { return false }
func (r failingRows) Err() error                                   { return r.err }

type discardSink struct{}

func (discardSink) Begin(*arrow.Schema) error     { return nil }
func (discardSink) Write(arrow.RecordBatch) error { return nil }
func (discardSink) End(queryengine.Stats) error   { return nil }

// TestStreamKeepsErrorPosition: a failure that arrives with the rows keeps its
// position inside the statement the user wrote, like one from the query call
// (#1204).
func TestStreamKeepsErrorPosition(t *testing.T) {
	t.Parallel()
	original := "CREATE TABLE outcome_probe (\n  c no_such_type)"
	tagged := queryengine.TagStatement(original, "tag")
	prefix := len(tagged) - len(original)
	rows := failingRows{err: &pgconn.PgError{Code: "42704", Message: "type \"no_such_type\" does not exist", Position: int32(prefix + 34)}}

	err := (&session{}).stream(rows, original, tagged, discardSink{}, time.Now())
	line, column, ok := queryengine.PositionOf(err)
	if !ok || line != 2 || column != 5 {
		t.Fatalf("position = %d:%d ok=%v, want 2:5 (err %v)", line, column, ok, err)
	}
	if got := queryengine.CodeOf(err); got == "" {
		t.Error("the failure lost its code")
	}
}
