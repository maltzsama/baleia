// Package testdb gives tests a throwaway database migrated to the latest
// version, on the server of BALEIA_TEST_DATABASE_URL (a role allowed to
// CREATE DATABASE). Tests that need it skip without that variable, except in
// CI (CI=true), where a missing database is a failure, not a silent skip.
package testdb

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/maltzsama/baleia/internal/store"
	"gorm.io/gorm"
)

// Parallel tests share one server (#374). At most maxTests top-level tests
// of a process hold test databases at a time, each database reached through
// at most adminConns+poolConns connections: with every package of the module
// in its own process, the total stays under Postgres' default
// max_connections.
//
// BALEIA_TESTDB_MAX_TESTS raises the bound for a server sized for it: CI sets
// it (and gives the database service a larger max_connections) so the DB-backed
// suites run wider; the default keeps a local run against a stock Postgres
// (max_connections=100) from exhausting the server.
const (
	adminConns = 1
	poolConns  = 4
)

var maxTests = func() int {
	if n, err := strconv.Atoi(os.Getenv("BALEIA_TESTDB_MAX_TESTS")); err == nil && n > 0 {
		return n
	}
	return 4
}()

// slots bounds the top-level tests that hold databases at once. A test and
// its subtests share one slot however many databases they open: a test that
// opens a second database while holding the first must not wait for itself.
var (
	slots   = make(chan struct{}, maxTests)
	holders sync.Map // top-level test name -> *holder
)

type holder struct {
	mu sync.Mutex
	n  int // databases the test holds
}

// acquire takes the test's slot, if it does not hold it yet, and gives it
// back with the test's last database.
func acquire(t *testing.T) {
	t.Helper()
	root, _, _ := strings.Cut(t.Name(), "/")
	v, _ := holders.LoadOrStore(root, &holder{})
	h, _ := v.(*holder) // only *holder is ever stored
	h.mu.Lock()
	if h.n == 0 {
		slots <- struct{}{}
	}
	h.n++
	h.mu.Unlock()
	t.Cleanup(func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.n--; h.n == 0 {
			<-slots
		}
	})
}

// New creates the database, migrates it with the GORM store migrations and
// drops it when the test ends, returning the GORM connection the application
// uses. On Postgres the database is a clone of a migrated template, so there is
// nothing to migrate here. Parallel tests wait for a free slot; see acquire.
func New(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := DSN(t)
	ctx := context.Background()
	db, err := openTestStore(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeDB(db) })
	return db
}

// DSN is New for a test that opens the database itself, as a process does: it
// returns the address of a migrated throwaway database.
func DSN(t *testing.T) string {
	t.Helper()
	dsn, cloned := createDatabase(t)
	if !cloned {
		if err := migrate(context.Background(), dsn); err != nil {
			t.Fatal(err)
		}
	}
	return dsn
}

// createDatabase makes a test database on the test server and registers its
// drop. On Postgres it clones the migrated template (see ensurePostgresTemplate)
// and reports cloned=true so the caller skips migrating it again; on
// MySQL/MariaDB it copies the migrated template (see ensureMySQLTemplate) for
// the same reason. The slot is registered first, so it is given back last:
// after the drop.
func createDatabase(t *testing.T) (dsn string, cloned bool) {
	t.Helper()
	admin := os.Getenv("BALEIA_TEST_DATABASE_URL")
	if admin == "" {
		if os.Getenv("CI") == "true" {
			t.Fatal("BALEIA_TEST_DATABASE_URL not set in CI: DB-backed tests would be skipped")
		}
		t.Skip("BALEIA_TEST_DATABASE_URL not set")
	}
	acquire(t)
	ctx := context.Background()
	// Random, not time-based: parallel tests must never pick the same name.
	name := "baleia_test_" + strings.ToLower(rand.Text()[:16])
	backend, err := store.BackendFromDSN(admin)
	if err != nil {
		t.Fatal(err)
	}
	create, drop, child := "", "", ""
	if backend == store.Postgres {
		template, err := ensurePostgresTemplate()
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(admin)
		if err != nil {
			t.Fatal(err)
		}
		u.Path = "/" + name
		child = u.String()
		create = "CREATE DATABASE " + name
		if template != "" {
			create += " TEMPLATE " + template
			cloned = true
		}
		drop = "DROP DATABASE IF EXISTS " + name + " WITH (FORCE)"
	} else {
		adminDSN, childDSN, c, d, err := mysqlTestDSNs(admin, name)
		if err != nil {
			t.Fatal(err)
		}
		admin, child, create, drop = adminDSN, childDSN, c, d
	}
	adminDB, err := openAdmin(ctx, admin, backend)
	if err != nil {
		t.Fatal(err)
	}
	if err := adminDB.WithContext(ctx).Exec(create).Error; err != nil {
		_ = closeDB(adminDB)
		t.Fatal(err)
	}
	// Registered before anything else can fail, so a broken migration
	// leaves no database behind. Cleanups run last-in first-out: the test
	// store below is closed before this drops the database.
	t.Cleanup(func() {
		_ = adminDB.Exec(drop).Error
		_ = closeDB(adminDB)
	})
	if backend == store.MySQL && !cloned {
		template, err := ensureMySQLTemplate()
		if err != nil {
			t.Fatal(err)
		}
		if template != "" {
			if err := cloneMySQLTemplate(ctx, adminDB, child, template); err != nil {
				t.Fatal(err)
			}
			cloned = true
		}
	}
	return child, cloned
}

// templateLockKey serializes template creation across the package processes
// that share the test server: every Go package runs in its own process.
const templateLockKey int64 = 0x62616c656961 // "baleia"

var (
	templateOnce sync.Once
	templateName string
	templateErr  error
)

// ensurePostgresTemplate returns the name of a Postgres database already
// migrated to the latest schema and shared by every test database on the
// server. Cloning it with CREATE DATABASE ... TEMPLATE copies the files in
// milliseconds instead of re-running the migrations for every test, which
// dominated the DB-backed suites. The name is versioned by the latest
// migration, so a schema change rotates to a fresh template. MySQL and MariaDB
// have no cheap clone and return "" to keep migrating per database.
func ensurePostgresTemplate() (string, error) {
	templateOnce.Do(func() {
		templateName, templateErr = createPostgresTemplate()
	})
	return templateName, templateErr
}

func createPostgresTemplate() (string, error) {
	admin := os.Getenv("BALEIA_TEST_DATABASE_URL")
	backend, err := store.BackendFromDSN(admin)
	if err != nil {
		return "", err
	}
	if backend != store.Postgres {
		return "", nil
	}
	reg, err := store.AllMigrations()
	if err != nil {
		return "", err
	}
	var latest int64
	for _, m := range reg.All() {
		latest = max(latest, m.Version)
	}
	name := fmt.Sprintf("baleia_test_template_v%d", latest)
	build := name + "_build"

	ctx := context.Background()
	adminDB, err := openAdmin(ctx, admin, backend)
	if err != nil {
		return "", err
	}
	defer func() { _ = closeDB(adminDB) }()

	// One creator at a time across the processes sharing the server. A crashed
	// runner releases the lock with its session.
	if err := adminDB.WithContext(ctx).Exec("SELECT pg_advisory_lock(?)", templateLockKey).Error; err != nil {
		return "", fmt.Errorf("lock the test template: %w", err)
	}
	defer func() {
		_ = adminDB.WithContext(context.WithoutCancel(ctx)).
			Exec("SELECT pg_advisory_unlock(?)", templateLockKey).Error
	}()

	var exists int
	if err := adminDB.WithContext(ctx).
		Raw("SELECT count(*) FROM pg_database WHERE datname = ?", name).
		Scan(&exists).Error; err != nil {
		return "", fmt.Errorf("look up the test template: %w", err)
	}
	if exists > 0 {
		return name, nil
	}

	// Build under a scratch name and rename it into place, so the final name
	// only appears once the schema is complete: a crash mid-migration cannot
	// leave a half-migrated template for the next run to clone.
	_ = adminDB.WithContext(ctx).Exec("DROP DATABASE IF EXISTS " + build + " WITH (FORCE)").Error
	if err := adminDB.WithContext(ctx).Exec("CREATE DATABASE " + build).Error; err != nil {
		return "", fmt.Errorf("create the test template: %w", err)
	}
	u, err := url.Parse(admin)
	if err != nil {
		return "", err
	}
	u.Path = "/" + build
	if err := migrate(ctx, u.String()); err != nil {
		return "", err
	}
	// migrate closed its connection; the scratch database has no sessions now.
	if err := adminDB.WithContext(ctx).Exec("ALTER DATABASE " + build + " RENAME TO " + name).Error; err != nil {
		return "", fmt.Errorf("finish the test template: %w", err)
	}
	return name, nil
}

// mysqlTemplateLockName serializes template creation across the package
// processes that share the test server. MySQL has no advisory lock; GET_LOCK
// holds a session lock, and openAdmin caps the pool at one connection so the
// lock and its release always run on the same session.
const mysqlTemplateLockName = "baleia_test_template_mysql"

// mysqlTemplateReadyTable marks a complete template. MySQL cannot rename a
// database into place the way Postgres can, so a crash mid-migration could
// otherwise leave a half-migrated template for the next run to copy.
const mysqlTemplateReadyTable = "baleia_test_template_ready"

var (
	mysqlTemplateOnce sync.Once
	mysqlTemplateName string
	mysqlTemplateErr  error
)

// ensureMySQLTemplate returns the name of a MySQL/MariaDB database already
// migrated to the latest schema and shared by every test database on the
// server. MySQL has no CREATE DATABASE ... TEMPLATE, so each test copies this
// template's tables and rows instead of re-running the migrations, which
// dominated the suite. The name is versioned by the latest migration, so a
// schema change rotates to a fresh template.
func ensureMySQLTemplate() (string, error) {
	mysqlTemplateOnce.Do(func() {
		mysqlTemplateName, mysqlTemplateErr = createMySQLTemplate()
	})
	return mysqlTemplateName, mysqlTemplateErr
}

func createMySQLTemplate() (string, error) {
	admin := os.Getenv("BALEIA_TEST_DATABASE_URL")
	backend, err := store.BackendFromDSN(admin)
	if err != nil {
		return "", err
	}
	if backend != store.MySQL {
		return "", nil
	}
	reg, err := store.AllMigrations()
	if err != nil {
		return "", err
	}
	var latest int64
	for _, m := range reg.All() {
		latest = max(latest, m.Version)
	}
	name := fmt.Sprintf("baleia_test_template_mysql_v%d", latest)
	create := "CREATE DATABASE `" + name + "`"
	drop := "DROP DATABASE IF EXISTS `" + name + "`"

	ctx := context.Background()
	adminDSN, templateDSN, _, _, err := mysqlTestDSNs(admin, name)
	if err != nil {
		return "", err
	}
	adminDB, err := openAdmin(ctx, adminDSN, backend)
	if err != nil {
		return "", err
	}
	defer func() { _ = closeDB(adminDB) }()

	var locked int64
	if err := adminDB.WithContext(ctx).
		Raw("SELECT GET_LOCK(?, 120)", mysqlTemplateLockName).Row().Scan(&locked); err != nil {
		return "", fmt.Errorf("lock the MySQL test template: %w", err)
	}
	if locked != 1 {
		return "", fmt.Errorf("lock the MySQL test template: timed out")
	}
	defer func() {
		_ = adminDB.WithContext(context.WithoutCancel(ctx)).
			Exec("SELECT RELEASE_LOCK(?)", mysqlTemplateLockName).Error
	}()

	ready, err := mysqlTemplateReady(ctx, adminDB, name)
	if err != nil {
		return "", fmt.Errorf("look up the MySQL test template: %w", err)
	}
	if ready {
		return name, nil
	}
	_ = adminDB.WithContext(ctx).Exec(drop).Error
	if err := adminDB.WithContext(ctx).Exec(create).Error; err != nil {
		return "", fmt.Errorf("create the MySQL test template: %w", err)
	}
	if err := migrate(ctx, templateDSN); err != nil {
		_ = adminDB.WithContext(context.WithoutCancel(ctx)).Exec(drop).Error
		return "", err
	}
	if err := adminDB.WithContext(ctx).
		Exec("CREATE TABLE `" + name + "`.`" + mysqlTemplateReadyTable + "` (id int primary key)").Error; err != nil {
		return "", fmt.Errorf("mark the MySQL test template ready: %w", err)
	}
	return name, nil
}

// mysqlTemplateReady reports whether the named template has its ready table,
// meaning the migration ran to completion.
func mysqlTemplateReady(ctx context.Context, adminDB *gorm.DB, name string) (bool, error) {
	var count int64
	err := adminDB.WithContext(ctx).
		Raw("SELECT count(*) FROM information_schema.tables WHERE table_schema = ? AND table_name = ?",
			name, mysqlTemplateReadyTable).
		Scan(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// mysqlTableDef is one table of the MySQL template: its name and the CREATE
// TABLE statement MySQL reports for it (partitions, indexes, checks and foreign
// keys included). The template is immutable once ready, so the definitions are
// read once per process instead of once per clone.
type mysqlTableDef struct {
	name   string
	create string
}

var (
	mysqlDDLOnce sync.Once
	mysqlDDL     []mysqlTableDef
	mysqlDDLErr  error
)

func mysqlTemplateDDL(ctx context.Context, adminDB *gorm.DB, template string) ([]mysqlTableDef, error) {
	mysqlDDLOnce.Do(func() {
		var tables []string
		if err := adminDB.WithContext(ctx).
			Raw("SELECT table_name FROM information_schema.tables WHERE table_schema = ? AND table_name <> ? ORDER BY table_name",
				template, mysqlTemplateReadyTable).
			Scan(&tables).Error; err != nil {
			mysqlDDLErr = fmt.Errorf("list the MySQL test template tables: %w", err)
			return
		}
		defs := make([]mysqlTableDef, 0, len(tables))
		for _, table := range tables {
			var name, stmt string
			if err := adminDB.WithContext(ctx).
				Raw("SHOW CREATE TABLE `"+template+"`.`"+table+"`").
				Row().Scan(&name, &stmt); err != nil {
				mysqlDDLErr = fmt.Errorf("read the definition of %s: %w", table, err)
				return
			}
			defs = append(defs, mysqlTableDef{name: table, create: stmt})
		}
		mysqlDDL = defs
	})
	return mysqlDDL, mysqlDDLErr
}

// cloneMySQLTemplate copies the migrated template into the fresh database named
// by childDSN: each table's CREATE TABLE as MySQL reports it (partitions,
// indexes, checks and foreign keys included) and its rows (the seed rows the
// migrations write; the template has no test data). A single connection runs
// the whole clone, because FOREIGN_KEY_CHECKS is session state; with it off,
// MySQL accepts the tables in any order even when a foreign key references one
// not created yet.
func cloneMySQLTemplate(ctx context.Context, adminDB *gorm.DB, childDSN, template string) error {
	defs, err := mysqlTemplateDDL(ctx, adminDB, template)
	if err != nil {
		return err
	}
	child, err := store.Open(ctx, childDSN, store.MySQL, store.Options{
		MaxOpenConns: 1, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		return fmt.Errorf("open the cloned MySQL test database: %w", err)
	}
	defer func() { _ = closeDB(child) }()
	if err := child.WithContext(ctx).Exec("SET FOREIGN_KEY_CHECKS=0").Error; err != nil {
		return fmt.Errorf("disable foreign key checks: %w", err)
	}
	defer func() {
		_ = child.WithContext(context.WithoutCancel(ctx)).Exec("SET FOREIGN_KEY_CHECKS=1").Error
	}()
	for _, def := range defs {
		if err := child.WithContext(ctx).Exec(def.create).Error; err != nil {
			return fmt.Errorf("create table %s: %w", def.name, err)
		}
	}
	for _, def := range defs {
		if err := child.WithContext(ctx).
			Exec("INSERT INTO `" + def.name + "` SELECT * FROM `" + template + "`.`" + def.name + "`").Error; err != nil {
			return fmt.Errorf("copy rows of %s: %w", def.name, err)
		}
	}
	return nil
}

// mysqlTestDSNs splits the go-sql-driver DSN into the admin DSN (no database),
// the child DSN (the new database) and the CREATE/DROP statements.
func mysqlTestDSNs(base, name string) (adminDSN, childDSN, create, drop string, err error) {
	idx := strings.LastIndex(base, ")/")
	if idx < 0 {
		return "", "", "", "", fmt.Errorf("mysql test DSN must contain )/: %q", base)
	}
	prefix, rest := base[:idx+2], base[idx+2:]
	_, params, hasParams := strings.Cut(rest, "?")
	sep := ""
	if hasParams {
		sep = "?" + params
	}
	return prefix + sep, prefix + name + sep,
		"CREATE DATABASE `" + name + "`", "DROP DATABASE IF EXISTS `" + name + "`", nil
}

// migrate creates the schema through the GORM store registry (ADR 0020). It
// runs once per Postgres server to build the shared template (serialized by the
// advisory lock in createPostgresTemplate), and per database on MySQL/MariaDB,
// where those databases are independent and need no cross-process lock.
func migrate(ctx context.Context, dsn string) error {
	backend, err := store.BackendFromDSN(dsn)
	if err != nil {
		return err
	}
	gdb, err := store.Open(ctx, dsn, backend, store.Options{Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		return err
	}
	defer func() { _ = store.Close(gdb) }()
	reg, err := store.AllMigrations()
	if err != nil {
		return err
	}
	_, err = store.NewRunner(gdb, reg, slog.New(slog.DiscardHandler)).Up(ctx)
	return err
}

// openAdmin opens the maintenance connection used to create and drop the
// throwaway database.
func openAdmin(ctx context.Context, dsn string, backend store.Backend) (*gorm.DB, error) {
	db, err := store.Open(ctx, dsn, backend, store.Options{
		MaxOpenConns: adminConns, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		return nil, fmt.Errorf("open test database admin: %w", err)
	}
	return db, nil
}

// openTestStore opens the throwaway database's GORM connection.
func openTestStore(ctx context.Context, dsn string) (*gorm.DB, error) {
	backend, err := store.BackendFromDSN(dsn)
	if err != nil {
		return nil, err
	}
	db, err := store.Open(ctx, dsn, backend, store.Options{
		MaxOpenConns: poolConns, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		return nil, fmt.Errorf("open test store: %w", err)
	}
	return db, nil
}

func closeDB(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	return store.Close(db)
}
