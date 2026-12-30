package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/maltzsama/baleia/internal/persistence/partitioning"
	"github.com/maltzsama/baleia/internal/store/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

// Re-partitioning of the append-only tables (ADR 0024 and 0026, issues #948 and #958). The
// transition is expressed with the ORM and the PartitionManager seam: the only
// SQL it needs (partition DDL, the key swap, the id sequence) lives in the
// adapter, and the backend is told apart by Capabilities, never by dialect name.

const (
	// partitionDaysAhead is how many days past today the migration provisions,
	// the horizon BALEIA_PARTITION_DAYS_AHEAD keeps for the audit-partitions
	// schedule (ADR 0026). Engines with a catch-all partition take later days in
	// it; PostgreSQL does not.
	partitionDaysAhead = 14
	// dailyHistoryDays is how far back history is partitioned by day where the
	// number of partitions has to stay small: the default retention window of 45
	// days plus its 1-day grace. Older history is partitioned by month (ADR 0037).
	dailyHistoryDays = 46
	// copyBatch is the number of rows moved per round trip when a table is
	// converted by copy (PostgreSQL).
	copyBatch = 500
	// backfillBatch is the number of parents resolved per backfill round.
	backfillBatch = 500
)

// partitionedTable is one table that becomes range-partitioned.
type partitionedTable struct {
	model any
	spec  partitioning.Spec
	// copyRows moves the rows of the set-aside legacy table into the
	// partitioned one, with their ids.
	copyRows func(db *gorm.DB, legacy string) error
	// idColumn names an auto-generated id that stays one global sequence.
	idColumn string
}

func rangeSpec(table, column string) partitioning.Spec {
	return partitioning.Spec{Table: table, Column: column, Strategy: partitioning.Range, Interval: partitioning.Daily}
}

// partitionedTables lists the partitioned tables, parents before children,
// with how each is copied when its engine converts by copy.
func partitionedTables() []partitionedTable {
	copiers := map[string]func(*gorm.DB, string) error{
		"query_executions": copyRows[model.QueryExecution],
		"query_statements": copyRows[model.QueryStatement],
		"audit_events":     copyRows[model.AuditEvent],
	}
	var out []partitionedTable
	for _, p := range model.PartitionedTables() {
		t := partitionedTable{model: p.Model, spec: rangeSpec(p.Table, p.Column), copyRows: copiers[p.Table]}
		if p.Table == "audit_events" {
			t.idColumn = "id"
		}
		out = append(out, t)
	}
	return out
}

func isPartitioned(table string) bool {
	for _, t := range partitionedTables() {
		if t.spec.Table == table {
			return true
		}
	}
	return false
}

// Nullable shims, one per table that gains the parent's month. They let the
// column be added nullable to a table that already has rows; the model's NOT
// NULL is applied once the column is backfilled.
type (
	statementMonth struct {
		ExecutionStartedAt *time.Time `gorm:"column:execution_started_at"`
	}
	referenceMonth struct {
		ExecutionStartedAt *time.Time `gorm:"column:execution_started_at"`
	}
	joinMonth struct {
		ExecutionStartedAt *time.Time `gorm:"column:execution_started_at"`
	}
	snapshotMonth struct {
		ExecutionStartedAt *time.Time `gorm:"column:execution_started_at"`
	}
)

func (statementMonth) TableName() string { return "query_statements" }
func (referenceMonth) TableName() string { return "statement_references" }
func (joinMonth) TableName() string      { return "statement_joins" }
func (snapshotMonth) TableName() string  { return "trino_query_snapshots" }

// monthColumn is the denormalized execution_started_at of one child table.
type monthColumn struct {
	shim    any
	model   any
	table   string // the child table
	fk      string // column holding the parent's id
	parent  string // the parent table
	parentV string // the parent's month column
	notNull bool   // the model declares the column NOT NULL
}

func monthColumns() []monthColumn {
	return []monthColumn{
		{shim: &statementMonth{}, model: &model.QueryStatement{}, table: "query_statements", fk: "execution_id", parent: "query_executions", parentV: "started_at", notNull: true},
		{shim: &snapshotMonth{}, model: &model.TrinoQuerySnapshot{}, table: "trino_query_snapshots", fk: "execution_id", parent: "query_executions", parentV: "started_at"},
		{shim: &referenceMonth{}, model: &model.StatementReference{}, table: "statement_references", fk: "statement_id", parent: "query_statements", parentV: "execution_started_at", notNull: true},
		{shim: &joinMonth{}, model: &model.StatementJoin{}, table: "statement_joins", fk: "statement_id", parent: "query_statements", parentV: "execution_started_at", notNull: true},
	}
}

// repartitionQueryHistory moves audit_events, query_executions and
// query_statements to range partitions keyed by the parent's timestamp, daily
// except for old history where partitions must be few (ADR 0037), and the
// foreign keys that reference them to composite ones.
//
// It runs in stages, each its own transaction, because one partition per day of
// history multiplies the relations a single transaction locks: converting a
// year of history at once exhausts PostgreSQL's lock table
// (max_locks_per_transaction). The stages are the preparation (month column,
// backfill), one transaction per old foreign key dropped, one conversion per
// table, and the new foreign keys. Every stage is idempotent, and each table converts
// atomically, so a failed run leaves whole tables either converted or untouched
// and a rerun continues from there. A failed copy validation aborts the table's
// conversion and keeps its original rows.
func repartitionQueryHistory(db *gorm.DB) error {
	if err := db.Transaction(prepareRepartition); err != nil {
		return err
	}
	if err := dropHistoryForeignKeys(db); err != nil {
		return err
	}
	if err := partitionTables(db); err != nil {
		return err
	}
	return createHistoryForeignKeys(db)
}

// createHistoryForeignKeys adds the foreign keys of the history models, one
// transaction per constraint: a constraint on a partitioned table is cloned
// onto every partition and locks all of them until it commits.
func createHistoryForeignKeys(db *gorm.DB) error {
	missing, err := missingForeignKeys(db, historyModels())
	if err != nil {
		return err
	}
	for _, fk := range missing {
		err := db.Transaction(func(tx *gorm.DB) error {
			if tx.Migrator().HasConstraint(fk.model, fk.name) {
				return nil
			}
			return tx.Migrator().CreateConstraint(fk.model, fk.name)
		})
		if err != nil {
			return fmt.Errorf("create foreign key %s on %T: %w", fk.name, fk.model, err)
		}
	}
	return nil
}

// prepareRepartition adds and backfills the parent's timestamp on the child
// tables.
func prepareRepartition(tx *gorm.DB) error {
	cols := monthColumns()
	for _, c := range cols {
		if !tx.Migrator().HasColumn(c.shim, "ExecutionStartedAt") {
			if err := tx.Migrator().AddColumn(c.shim, "ExecutionStartedAt"); err != nil {
				return fmt.Errorf("add execution_started_at: %w", err)
			}
		}
	}
	// Parents first: a reference reads the month its statement just got.
	for _, c := range cols {
		if err := backfillMonth(tx, c); err != nil {
			return err
		}
	}
	for _, c := range cols {
		if c.notNull {
			if err := requireNotNull(tx, c.model); err != nil {
				return err
			}
		}
	}
	return nil
}

// historyModels are the models whose foreign keys the transition touches.
func historyModels() []any {
	return []any{
		&model.QueryExecution{}, &model.QueryStatement{}, &model.AuditEvent{},
		&model.TrinoQuerySnapshot{}, &model.StatementReference{}, &model.StatementJoin{},
	}
}

// backfillMonth fills execution_started_at from the parent row, in batches of
// parents, in Go. It resumes where it stopped: only rows still NULL are read.
func backfillMonth(db *gorm.DB, c monthColumn) error {
	for {
		var ids []string
		// Table, not Model: updating a model's key column would leave the value
		// behind as a condition for the next statement built on the same model.
		if err := db.Table(c.table).
			Where("execution_started_at IS NULL AND "+c.fk+" IS NOT NULL").
			Distinct(c.fk).Limit(backfillBatch).Pluck(c.fk, &ids).Error; err != nil {
			return fmt.Errorf("backfill execution_started_at: read parents: %w", err)
		}
		if len(ids) == 0 {
			return nil
		}
		months, err := parentMonths(db, c, ids)
		if err != nil {
			return err
		}
		if len(months) == 0 {
			return fmt.Errorf("backfill execution_started_at: %d rows reference parents that do not exist (first: %s)", len(ids), ids[0])
		}
		// Parents that share a month are updated together.
		byMonth := map[int64][]string{}
		at := map[int64]time.Time{}
		for id, m := range months {
			key := m.UnixNano()
			byMonth[key] = append(byMonth[key], id)
			at[key] = m
		}
		var updated int64
		for key, group := range byMonth {
			res := db.Table(c.table).
				Where(c.fk+" IN ? AND execution_started_at IS NULL", group).
				Update("execution_started_at", at[key])
			if res.Error != nil {
				return fmt.Errorf("backfill execution_started_at: %w", res.Error)
			}
			updated += res.RowsAffected
		}
		// A round that changes nothing would repeat forever.
		if updated == 0 {
			return fmt.Errorf("backfill execution_started_at on %T made no progress", c.table)
		}
	}
}

// parentMonths returns the parents' month by id.
func parentMonths(db *gorm.DB, c monthColumn, ids []string) (map[string]time.Time, error) {
	rows, err := db.Table(c.parent).Select("id", c.parentV).Where("id IN ?", ids).Rows()
	if err != nil {
		return nil, fmt.Errorf("backfill execution_started_at: read months: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]time.Time, len(ids))
	for rows.Next() {
		var id string
		var month time.Time
		if err := rows.Scan(&id, &month); err != nil {
			return nil, fmt.Errorf("backfill execution_started_at: scan: %w", err)
		}
		out[id] = month
	}
	return out, rows.Err()
}

// requireNotNull applies the model's NOT NULL to a column that was added
// nullable, unless the column already is.
func requireNotNull(db *gorm.DB, m any) error {
	types, err := db.Migrator().ColumnTypes(m)
	if err != nil {
		return fmt.Errorf("read columns: %w", err)
	}
	for _, ct := range types {
		if ct.Name() != "execution_started_at" {
			continue
		}
		if nullable, ok := ct.Nullable(); ok && !nullable {
			return nil
		}
	}
	if err := db.Migrator().AlterColumn(m, "ExecutionStartedAt"); err != nil {
		return fmt.Errorf("require execution_started_at: %w", err)
	}
	return nil
}

// historyForeignKeys returns every belongs-to relation that has a partitioned
// table on either side: the key a partitioned table references changes shape,
// and an engine that forbids foreign keys on partitioned tables drops them all.
func historyForeignKeys(db *gorm.DB) ([]foreignKey, error) {
	var out []foreignKey
	for _, m := range Models() {
		stmt := &gorm.Statement{DB: db}
		if err := stmt.Parse(m); err != nil {
			return nil, err
		}
		for name, rel := range stmt.Schema.Relationships.Relations {
			if rel.Type != schema.BelongsTo {
				continue
			}
			if touchesPartitioned(stmt.Schema.Table, rel.FieldSchema.Table) {
				out = append(out, foreignKey{model: m, name: name, tables: []string{stmt.Schema.Table, rel.FieldSchema.Table}})
			}
		}
	}
	return out, nil
}

type foreignKey struct {
	model any
	name  string
	// tables are the owner and the referenced table, set by historyForeignKeys.
	tables []string
}

// isConverted reports whether every partitioned table the key touches is in
// converted.
func (fk foreignKey) isConverted(converted map[string]bool) bool {
	for _, t := range fk.tables {
		if isPartitioned(t) && !converted[t] {
			return false
		}
	}
	return true
}

func touchesPartitioned(tables ...string) bool {
	for _, t := range tables {
		if isPartitioned(t) {
			return true
		}
	}
	return false
}

// dropHistoryForeignKeys drops the foreign keys whose shape is about to change,
// one transaction per constraint: on a partitioned table a drop locks every
// partition until it commits. A key whose partitioned tables are all converted
// already has the new shape, or is not there yet, and is left alone.
func dropHistoryForeignKeys(db *gorm.DB) error {
	fks, err := historyForeignKeys(db)
	if err != nil {
		return err
	}
	converted, err := convertedTables(db)
	if err != nil {
		return err
	}
	for _, fk := range fks {
		if fk.isConverted(converted) {
			continue
		}
		err := db.Transaction(func(tx *gorm.DB) error {
			if !tx.Migrator().HasConstraint(fk.model, fk.name) {
				return nil
			}
			return tx.Migrator().DropConstraint(fk.model, fk.name)
		})
		if err != nil {
			return fmt.Errorf("drop foreign key %s on %T: %w", fk.name, fk.model, err)
		}
	}
	return nil
}

// convertedTables returns the partitioned tables that already have partitions.
func convertedTables(db *gorm.DB) (map[string]bool, error) {
	pm, err := partitionManager(db)
	if err != nil || pm == nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, t := range partitionedTables() {
		parts, err := pm.ListPartitions(statementContext(db), t.spec.Table)
		if err != nil {
			return nil, fmt.Errorf("list partitions of %s: %w", t.spec.Table, err)
		}
		out[t.spec.Table] = len(parts) > 0
	}
	return out, nil
}

// partitionManager returns the adapter of db's backend, or nil when the backend
// keeps plain tables.
func partitionManager(db *gorm.DB) (partitioning.Manager, error) {
	if !partitioning.CapabilitiesFor(db).Implemented {
		return nil, nil
	}
	pm, err := partitioning.New(db)
	if errors.Is(err, partitioning.ErrNotImplemented) || errors.Is(err, partitioning.ErrUnsupportedPartitioning) {
		return nil, nil
	}
	return pm, err
}

func statementContext(db *gorm.DB) context.Context {
	if ctx := db.Statement.Context; ctx != nil {
		return ctx
	}
	return context.Background()
}

// partitionTables provisions every partitioned table through the adapter, one
// transaction per table. A backend with no adapter keeps its plain tables: the
// schema still changes shape, but nothing is partitioned.
func partitionTables(db *gorm.DB) error {
	if pm, err := partitionManager(db); err != nil || pm == nil {
		return err
	}
	ctx := statementContext(db)
	now := time.Now().UTC()
	for _, t := range partitionedTables() {
		err := db.Transaction(func(tx *gorm.DB) error {
			// The adapter is built on the transaction so its DDL and the copy
			// commit or roll back together.
			tpm, err := partitioning.New(tx)
			if err != nil {
				return err
			}
			ranges, err := tableRanges(ctx, tx, tpm, t, now)
			if err != nil {
				return err
			}
			for _, r := range ranges {
				spec := t.spec
				spec.Interval = r.interval
				if err := tpm.Provision(ctx, t.model, spec, r.from, r.until); err != nil {
					return fmt.Errorf("partition %s: %w", spec.Table, err)
				}
			}
			return finishConversion(ctx, tx, tpm, t)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// provisionRange is the partitions one Provision call creates.
type provisionRange struct {
	interval    partitioning.Interval
	from, until time.Time
}

// tableRanges returns what to provision for t. A converted table is only
// extended: asking it for its oldest row would lock every partition.
func tableRanges(ctx context.Context, db *gorm.DB, pm partitioning.Manager, t partitionedTable, now time.Time) ([]provisionRange, error) {
	existing, err := pm.ListPartitions(ctx, t.spec.Table)
	if err != nil {
		return nil, fmt.Errorf("list partitions of %s: %w", t.spec.Table, err)
	}
	if len(existing) > 0 {
		return []provisionRange{extensionRange(existing, now)}, nil
	}
	var oldest []time.Time
	if err := db.Model(t.model).Order(t.spec.Column).Limit(1).Pluck(t.spec.Column, &oldest).Error; err != nil {
		return nil, fmt.Errorf("oldest row of %s: %w", t.spec.Table, err)
	}
	var first time.Time
	if len(oldest) > 0 {
		first = oldest[0]
	}
	return conversionRanges(first, now, partitioning.CapabilitiesFor(db).LocksEveryPartition), nil
}

// conversionRanges returns the partitions of a plain table whose oldest row is
// at oldest (zero for an empty table), in order: from that day, or yesterday at
// the latest, through the horizon. The audit-partitions schedule only looks
// forward, so without yesterday a database's first day would be the one day
// nothing creates a partition for, and an event stamped just before midnight
// (clock skew between replicas, a write that straddles the boundary) would fail
// to write. With monthlyHistory, the months before dailyHistoryDays ago get one
// partition each.
func conversionRanges(oldest, now time.Time, monthlyHistory bool) []provisionRange {
	today := partitioning.Daily.Start(now)
	from := today.AddDate(0, 0, -1)
	if !oldest.IsZero() && oldest.Before(from) {
		from = partitioning.Daily.Start(oldest)
	}
	until := today.AddDate(0, 0, partitionDaysAhead+1)
	dailyFrom := partitioning.Monthly.Start(today.AddDate(0, 0, -dailyHistoryDays))
	if !monthlyHistory || !from.Before(dailyFrom) {
		return []provisionRange{{partitioning.Daily, from, until}}
	}
	return []provisionRange{
		{partitioning.Monthly, partitioning.Monthly.Start(from), dailyFrom},
		{partitioning.Daily, dailyFrom, until},
	}
}

// extensionRange returns the daily partitions to add to a converted table,
// whose partitions are existing, oldest first: from yesterday, or from where
// they end when that is earlier, so a late rerun leaves no gap.
func extensionRange(existing []partitioning.Partition, now time.Time) provisionRange {
	today := partitioning.Daily.Start(now)
	from := today.AddDate(0, 0, -1)
	if end := existing[len(existing)-1].Until; end.Before(from) {
		from = end
	}
	return provisionRange{partitioning.Daily, from, today.AddDate(0, 0, partitionDaysAhead+1)}
}

// finishConversion completes a conversion that set the old table aside: the
// rows are copied through the ORM with their ids, the id sequence moves past
// them, the copy is validated day by day, and only then the old table goes. A
// copy that does not match returns an error and the old table stays.
func finishConversion(ctx context.Context, db *gorm.DB, pm partitioning.Manager, t partitionedTable) error {
	legacy := partitioning.LegacyTable(t.spec.Table)
	if !db.Migrator().HasTable(legacy) {
		return nil
	}
	if err := t.copyRows(db, legacy); err != nil {
		return fmt.Errorf("copy %s into %s: %w", legacy, t.spec.Table, err)
	}
	if syncer, ok := pm.(partitioning.SequenceSyncer); ok && t.idColumn != "" {
		var last []int64
		if err := db.Model(t.model).Order(t.idColumn+" DESC").Limit(1).Pluck(t.idColumn, &last).Error; err != nil {
			return fmt.Errorf("last %s of %s: %w", t.idColumn, t.spec.Table, err)
		}
		if len(last) > 0 {
			if err := syncer.SyncSequence(ctx, t.spec.Table, t.idColumn, last[0]); err != nil {
				return err
			}
		}
	}
	if err := validateCopy(db, t, legacy); err != nil {
		return err
	}
	if err := db.Migrator().DropTable(legacy); err != nil {
		return fmt.Errorf("drop %s: %w", legacy, err)
	}
	return nil
}

// copyRows copies a legacy table into the table of T, preserving every column
// including the id. DO NOTHING makes a repeated copy harmless.
func copyRows[T any](db *gorm.DB, legacy string) error {
	var rows []T
	return db.Table(legacy).FindInBatches(&rows, copyBatch, func(_ *gorm.DB, _ int) error {
		return db.Session(&gorm.Session{NewDB: true}).
			Clauses(clause.OnConflict{DoNothing: true}).
			CreateInBatches(&rows, 100).Error
	}).Error
}
