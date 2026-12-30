package repo

import (
	"context"
	"fmt"
	stdlog "log"
	"strings"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/testdb"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// TestResultKeys: a key is saved once, read back by its object, and retention
// deletes the ones older than the cutoff, oldest first, a batch at a time.
func TestResultKeys(t *testing.T) {
	t.Parallel()
	r := New(testdb.New(t))
	ctx := context.Background()
	cutoff := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	name := func(i int) string {
		return fmt.Sprintf("query-results/3d6f1c2e-0000-4000-8000-000000000001/%d/0-%032d.arrow.enc", i, i)
	}
	// Three older than the cutoff, one at it, one newer.
	for i, at := range []time.Duration{-72 * time.Hour, -time.Hour, -time.Second, 0, time.Hour} {
		if err := r.InsertResultKey(ctx, name(i), fmt.Sprintf("v1:abcd1234:%d", i), cutoff.Add(at)); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.InsertResultKey(ctx, name(0), "other", cutoff); err == nil {
		t.Error("a second key for one object was saved")
	}
	if sealed, found, err := r.ResultKey(ctx, name(1)); err != nil || !found || sealed != "v1:abcd1234:1" {
		t.Fatalf("ResultKey = %q, %v, %v", sealed, found, err)
	}
	if _, found, err := r.ResultKey(ctx, name(9)); err != nil || found {
		t.Fatalf("missing key: found=%v, %v", found, err)
	}

	held := func() (out []int) {
		for i := range 5 {
			if _, found, err := r.ResultKey(ctx, name(i)); err != nil {
				t.Fatal(err)
			} else if found {
				out = append(out, i)
			}
		}
		return out
	}
	for _, want := range []struct {
		deleted int
		held    string
	}{{2, "[2 3 4]"}, {1, "[3 4]"}, {0, "[3 4]"}} {
		n, err := r.DeleteResultKeysBefore(ctx, cutoff, 2)
		if err != nil || n != want.deleted || fmt.Sprint(held()) != want.held {
			t.Fatalf("DeleteResultKeysBefore = %d, %v; held %v, want %d and %s", n, err, held(), want.deleted, want.held)
		}
	}

	if err := r.DeleteResultKeys(ctx, []string{name(3), name(9)}); err != nil || fmt.Sprint(held()) != "[4]" {
		t.Fatalf("DeleteResultKeys: %v, held %v", err, held())
	}
	if err := r.DeleteResultKeys(ctx, nil); err != nil {
		t.Fatal(err)
	}
}

// TestResultKeys_NotLogged: not even the most verbose store log carries an
// object key or a sealed key, of a statement that works or one that fails.
func TestResultKeys_NotLogged(t *testing.T) {
	t.Parallel()
	var log strings.Builder
	gdb := testdb.New(t).Session(&gorm.Session{Logger: gormlogger.New(
		stdlog.New(&log, "", 0), gormlogger.Config{LogLevel: gormlogger.Info})})
	r := New(gdb)
	ctx := context.Background()
	const object, sealed = "query-results/e/0/secret-object.arrow.enc", "v1:abcd1234:sealedkeybytes"

	for range 2 { // the second insert fails
		_ = r.InsertResultKey(ctx, object, sealed, time.Now())
	}
	if _, _, err := r.ResultKey(ctx, object); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteResultKeys(ctx, []string{object}); err != nil {
		t.Fatal(err)
	}
	if err := r.InsertResultKey(ctx, object, sealed, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.DeleteResultKeysBefore(ctx, time.Now().Add(time.Hour), 10); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "query_result_keys") {
		t.Fatal("the statements were not logged at all")
	}
	for _, secret := range []string{"secret-object", "sealedkeybytes"} {
		if strings.Contains(log.String(), secret) {
			t.Errorf("the log carries %q", secret)
		}
	}
}
