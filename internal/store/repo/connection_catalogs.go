package repo

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// An engine with a catalog_connection_id follows that connection (ADR 0032):
// its bindings are the connection's enabled source catalogs, under their
// warehouse names. Every write that changes that set locks the connection
// first, then calls bindConnectionCatalogs in the same transaction.

var forUpdate = clause.Locking{Strength: clause.LockingStrengthUpdate}

// LockCatalogConnection locks a connection's row until the transaction ends.
// A transaction that locks one of its catalogs before writing it calls this
// first, the order every catalog write takes.
func (r *Repo) LockCatalogConnection(ctx context.Context, id db.UUID) error {
	return lockConnection(r.Users.db.WithContext(ctx), UUIDString(id))
}

func lockConnection(tx *gorm.DB, id string) error {
	var rows []model.CatalogConnection
	return tx.Clauses(forUpdate).Select("id").Where("id = ?", id).Find(&rows).Error
}

// writeCatalog runs write on an existing catalog and then brings the engines
// that follow its connection up to date. An unknown catalog is left alone.
func (r *Repo) writeCatalog(ctx context.Context, id string, write func(tx *gorm.DB) error) error {
	return r.Users.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var cat model.Catalog
		err := tx.Select("connection_id").Where("id = ?", id).First(&cat).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := lockConnection(tx, string(cat.ConnectionID)); err != nil {
			return err
		}
		if err := write(tx); err != nil {
			return err
		}
		return bindConnectionCatalogs(tx, string(cat.ConnectionID))
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

// bindConnectionCatalogs makes the bindings of every engine that follows the
// connection match its catalogs. The reads lock their rows, so what is written
// from them does not change underneath.
func bindConnectionCatalogs(tx *gorm.DB, connectionID string) error {
	var engines []model.Engine
	if err := tx.Clauses(forUpdate).Select("id").Where("catalog_connection_id = ?", connectionID).
		Order("id").Find(&engines).Error; err != nil {
		return err
	}
	if len(engines) == 0 {
		return nil
	}
	var catalogs []model.Catalog
	if err := tx.Clauses(forUpdate).Where("connection_id = ? AND origin = ?", connectionID, "source").
		Order("id").Find(&catalogs).Error; err != nil {
		return err
	}
	// Oldest first: who gets a warehouse name that two catalogs share.
	slices.SortStableFunc(catalogs, func(a, b model.Catalog) int { return a.CreatedAt.Compare(b.CreatedAt) })
	ids := make([]string, len(catalogs))
	for i, c := range catalogs {
		ids[i] = string(c.ID)
	}
	for _, e := range engines {
		var rows []model.CatalogBinding
		if err := tx.Clauses(forUpdate).Where("engine_id = ? AND catalog_id IN ?", string(e.ID), ids).
			Order("id").Find(&rows).Error; err != nil {
			return err
		}
		if err := writeBindings(tx, string(e.ID), catalogs, rows); err != nil {
			return err
		}
	}
	return nil
}

// writeBindings applies one engine's changes. A disabled binding was taken off
// by an administrator: it stays off, and only its name may change.
func writeBindings(tx *gorm.DB, engineID string, catalogs []model.Catalog, rows []model.CatalogBinding) error {
	names := bindingNames(catalogs, rows)
	now := time.Now().UTC()
	bound := map[model.UUID]bool{}
	var renamed []model.CatalogBinding
	for _, row := range rows {
		name, ok := names[row.CatalogID]
		if !ok {
			if err := tx.Where("id = ?", string(row.ID)).Delete(&model.CatalogBinding{}).Error; err != nil {
				return err
			}
			continue
		}
		bound[row.CatalogID] = true
		if name != string(row.EngineCatalogName) {
			row.EngineCatalogName = model.Text(name)
			renamed = append(renamed, row)
		}
	}
	// After the deletes, which free the names these take.
	rename := func(id model.UUID, name model.Text) error {
		return tx.Model(&model.CatalogBinding{}).Where("id = ?", string(id)).
			Updates(map[string]any{"engine_catalog_name": name, "updated_at": now}).Error
	}
	// One may take the name another leaves, so several step aside first, to
	// names that no warehouse can have (usableEngineName).
	if len(renamed) > 1 {
		for _, row := range renamed {
			if err := rename(row.ID, model.Text("="+string(row.ID))); err != nil {
				return err
			}
		}
	}
	for _, row := range renamed {
		if err := rename(row.ID, row.EngineCatalogName); err != nil {
			return err
		}
	}
	connector := "iceberg"
	for _, c := range catalogs {
		name, ok := names[c.ID]
		if !ok || bound[c.ID] {
			continue
		}
		if err := tx.Create(&model.CatalogBinding{
			ID: model.UUID(NewUUID()), CatalogID: c.ID, EngineID: model.UUID(engineID),
			EngineCatalogName: model.Text(name), Connector: &connector, ExtraProps: model.JSON("{}"),
			Mode: "adopted", Enabled: true, LifecycleState: model.Text("active"),
			CreatedAt: now, UpdatedAt: now, StateChangedAt: now,
		}).Error; err != nil {
			return err
		}
	}
	return nil
}

// bindingNames says which catalogs have a binding and under which name. A
// name goes to the enabled catalog that already has it, else to the oldest. A
// disabled catalog keeps only a binding that is off and whose name is free.
func bindingNames(catalogs []model.Catalog, rows []model.CatalogBinding) map[model.UUID]string {
	warehouses := map[model.UUID]string{}
	for _, c := range catalogs {
		if c.Enabled && c.Warehouse != nil && usableEngineName(*c.Warehouse) {
			warehouses[c.ID] = *c.Warehouse
		}
	}
	names := map[model.UUID]string{}
	taken := map[string]bool{}
	// Names that differ only in case collide on MySQL and MariaDB.
	free := func(name string) bool { return name != "" && !taken[strings.ToLower(name)] }
	claim := func(id model.UUID, name string) {
		if free(name) {
			taken[strings.ToLower(name)] = true
			names[id] = name
		}
	}
	for _, row := range rows {
		if w := warehouses[row.CatalogID]; w == string(row.EngineCatalogName) {
			claim(row.CatalogID, w)
		}
	}
	// What an administrator took off is never dropped: it keeps its name
	// until its new warehouse is free.
	var off []model.CatalogBinding
	for _, row := range rows {
		enabled := slices.ContainsFunc(catalogs, func(c model.Catalog) bool { return c.ID == row.CatalogID && c.Enabled })
		if _, done := names[row.CatalogID]; !done && !row.Enabled && enabled {
			off = append(off, row)
			claim(row.CatalogID, string(row.EngineCatalogName))
		}
	}
	// A move frees a name that another may wait for.
	for moved := true; moved; {
		moved = false
		for _, row := range off {
			if w := warehouses[row.CatalogID]; free(w) {
				delete(taken, strings.ToLower(names[row.CatalogID]))
				claim(row.CatalogID, w)
				moved = true
			}
		}
	}
	for _, c := range catalogs {
		if _, done := names[c.ID]; !done {
			claim(c.ID, warehouses[c.ID])
		}
	}
	// Last: an enabled catalog that wants the name takes it.
	for _, row := range rows {
		if _, done := names[row.CatalogID]; !done && !row.Enabled {
			claim(row.CatalogID, string(row.EngineCatalogName))
		}
	}
	return names
}

// usableEngineName reports whether a warehouse fits a binding and a catalog
// scope. One that does not is left unbound: registering it must still work.
func usableEngineName(name string) bool {
	return name != "" && utf8.RuneCountInString(name) <= 128 && !strings.ContainsAny(name, ",=")
}
