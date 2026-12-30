package migrate

import (
	"context"
	"errors"
	"fmt"
	stdlog "log"
	"strings"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/crypto"
	"github.com/maltzsama/baleia/internal/resultstore"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/testdb"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

const oldEncKey = "old-key-0123456789abcdef0123456789"

// TestMigrateResultKeys: every data key of the previous encryption key moves to
// the current one over several batches, a second run does nothing, and one that
// opens under neither is counted and left as it is.
func TestMigrateResultKeys(t *testing.T) {
	t.Parallel()
	gdb := testdb.New(t)
	ctx := context.Background()
	r := repo.New(gdb)

	resultKeyring := func(current, previous string) *crypto.Keyring {
		kr, err := crypto.NewResultKeyring(current, previous)
		if err != nil {
			t.Fatal(err)
		}
		return kr
	}
	old, current := resultKeyring(oldEncKey, ""), resultKeyring(encKey, "")
	seal := func(kr *crypto.Keyring, name string) string {
		env, err := kr.Seal([]byte("data key of "+name), "query-result:"+name)
		if err != nil {
			t.Fatal(err)
		}
		return env
	}
	const stale = resultKeyBatch + 7
	name := func(i int) string { return fmt.Sprintf("query-results/e/0/%05d.arrow.enc", i) }
	for i := range stale {
		if err := r.InsertResultKey(ctx, name(i), seal(old, name(i)), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	fresh := seal(current, "query-results/fresh.enc")
	lost := seal(resultKeyring("lost-key-0123456789abcdef012345678", ""), "query-results/lost.enc")
	for n, env := range map[string]string{"query-results/fresh.enc": fresh, "query-results/lost.enc": lost} {
		if err := r.InsertResultKey(ctx, n, env, time.Now()); err != nil {
			t.Fatal(err)
		}
	}

	batches := 0
	inTx := func(fn func(ResultKeyStore) error) error {
		batches++
		return gdb.Transaction(func(tx *gorm.DB) error { return fn(NewResultKeyStore(tx)) })
	}
	rotation := resultKeyring(encKey, oldEncKey)
	res, err := MigrateResultKeys(ctx, inTx, rotation)
	if err != nil {
		t.Fatal(err)
	}
	if res != (ResultKeysResult{Resealed: stale, Skipped: 1, Failed: 1}) || batches != 2 {
		t.Fatalf("result = %+v in %d batches", res, batches)
	}
	for i := range stale {
		env, _, err := r.ResultKey(ctx, name(i))
		if err != nil {
			t.Fatal(err)
		}
		// Without the previous key, it opens: the rotation can be completed.
		if got, err := current.Open(env, "query-result:"+name(i)); err != nil || string(got) != "data key of "+name(i) {
			t.Fatalf("row %d: %q, %v", i, got, err)
		}
	}
	if env, _, _ := r.ResultKey(ctx, "query-results/lost.enc"); env != lost {
		t.Error("a row that does not open was rewritten")
	}

	res, err = MigrateResultKeys(ctx, inTx, rotation)
	if err != nil || res != (ResultKeysResult{Skipped: stale + 1, Failed: 1}) {
		t.Fatalf("second run = %+v, %v", res, err)
	}

	boom := errors.New("db down")
	if _, err := MigrateResultKeys(ctx, func(func(ResultKeyStore) error) error { return boom }, rotation); !errors.Is(err, boom) {
		t.Errorf("MigrateResultKeys = %v, want the store's error", err)
	}
}

func TestReseal_BoundToObject(t *testing.T) {
	t.Parallel()
	kr, err := crypto.NewResultKeyring(encKey, "")
	if err != nil {
		t.Fatal(err)
	}
	env, err := kr.Seal([]byte("k"), "query-result:a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resultstore.Reseal(kr, "b", env); err == nil {
		t.Error("a key was re-sealed under another object's name")
	}
}

// TestResultKeyStore_NotLogged: the re-seal writes no object key or sealed key
// to the store log.
func TestResultKeyStore_NotLogged(t *testing.T) {
	t.Parallel()
	var log strings.Builder
	gdb := testdb.New(t).Session(&gorm.Session{Logger: gormlogger.New(
		stdlog.New(&log, "", 0), gormlogger.Config{LogLevel: gormlogger.Info})})
	ctx := context.Background()
	s := NewResultKeyStore(gdb)
	if err := s.UpdateResultKey(ctx, "secret-object", "sealedkeybytes"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListResultKeys(ctx, "secret-object", 10); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "query_result_keys") {
		t.Fatal("the statements were not logged at all")
	}
	if strings.Contains(log.String(), "secret-object") || strings.Contains(log.String(), "sealedkeybytes") {
		t.Errorf("the log carries the values: %s", log.String())
	}
}
