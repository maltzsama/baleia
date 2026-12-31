package repo

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/catalogs"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/connections/polaris"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"gorm.io/gorm"
)

// Two rules say which catalogs may be on one warehouse:
//
//   - a Polaris catalog is registered once: no two enabled catalogs of Polaris
//     connections are on the same warehouse of the same realm;
//   - a catalog with published data policies is alone on its warehouse
//     (ADR 0033), of any kind and in any realm: a second one would read the
//     same tables without them.
//
// Every write that could break one locks the registration of catalogs and then
// the published pointer, before any other lock or read of its transaction. A
// publish over a revision does too. These transactions read committed data, so
// of two that overlap, the one that waits for those locks sees what the other
// committed in every read it makes after them.
//
// Nothing is published while data policies are off, and then there is no
// pointer to lock: the registration lock is what orders two catalog writes.
// With them on, the API and the worker publish an empty revision at startup,
// before anyone can write a policy. The first publication inserts the pointer
// before it locks anything else.

// LockPublishedPolicies locks the registration of catalogs and the published
// pointer until the transaction ends. A transaction that locks anything else
// before it changes a catalog calls this first.
func (r *Repo) LockPublishedPolicies(ctx context.Context) error {
	return lockPublishedPolicies(r.Users.db.WithContext(ctx))
}

func lockPublishedPolicies(tx *gorm.DB) error {
	if err := lockNamedRow(tx, catalogRegistrationLock); err != nil {
		return err
	}
	var rows []model.DataPolicyPointer
	return tx.Clauses(forUpdate).Where("id = ?", true).Find(&rows).Error
}

// warehouse says which warehouse a catalog is on. Letter case and the slash
// that may end an address do not tell two apart. It compares addresses, not
// servers: one server under two host names is two warehouses.
type warehouse struct{ kind, address, name string }

// addressKeys are the config values that make up the address of a connection
// without a url, which only some kinds have.
var addressKeys = []string{
	"host", "port", "database", "service_name", "path",
	"metastore_uri", "region", "catalog_id", "endpoint", "nodes",
}

// configOf returns the config values of a connection.
func configOf(conn model.CatalogConnection) (map[string]any, error) {
	var config map[string]any
	if len(conn.Config) > 0 {
		if err := json.Unmarshal([]byte(conn.Config), &config); err != nil {
			return nil, fmt.Errorf("read the config of connection %s: %w", conn.ID, err)
		}
	}
	return config, nil
}

func warehouseOf(conn model.CatalogConnection, name *string) (warehouse, error) {
	config, err := configOf(conn)
	if err != nil {
		return warehouse{}, err
	}
	address := strings.TrimRight(conn.URL, "/")
	if address == "" {
		parts := make([]string, len(addressKeys))
		for i, key := range addressKeys {
			if v := config[key]; v != nil {
				parts[i] = strings.TrimRight(fmt.Sprint(v), "/")
			}
		}
		address = strings.Join(parts, "\x00")
	}
	w := warehouse{kind: conn.Type, address: strings.ToLower(address)}
	if name != nil {
		w.name = *name
	}
	// A catalog without one is on the connection's own.
	if w.name == "" {
		w.name, _ = config["warehouse"].(string)
	}
	w.name = strings.ToLower(w.name)
	return w, nil
}

// polarisCatalog says which Polaris catalog a catalog registers. One server
// holds a warehouse name once in each of its realms, whose letter case counts.
type polarisCatalog struct {
	warehouse warehouse
	realm     string
}

func polarisCatalogOf(conn model.CatalogConnection, w warehouse) (polarisCatalog, error) {
	config, err := configOf(conn)
	if err != nil {
		return polarisCatalog{}, err
	}
	realm, _ := config["realm"].(string)
	return polarisCatalog{warehouse: w, realm: cmp.Or(realm, polaris.DefaultRealm)}, nil
}

// warehouseState is what decides which catalogs share a warehouse.
type warehouseState struct {
	connections map[model.UUID]model.CatalogConnection
	catalogs    map[model.UUID]model.Catalog
	policied    map[uuid.UUID]bool
}

func readWarehouseState(tx *gorm.DB, policied map[uuid.UUID]bool) (warehouseState, error) {
	var conns []model.CatalogConnection
	if err := tx.Select("id", "type", "url", "config").Find(&conns).Error; err != nil {
		return warehouseState{}, err
	}
	var rows []model.Catalog
	if err := tx.Select("id", "name", "connection_id", "warehouse", "enabled").
		Where("origin = ?", "source").Find(&rows).Error; err != nil {
		return warehouseState{}, err
	}
	s := warehouseState{
		connections: make(map[model.UUID]model.CatalogConnection, len(conns)),
		catalogs:    make(map[model.UUID]model.Catalog, len(rows)),
		policied:    policied,
	}
	for _, c := range conns {
		s.connections[c.ID] = c
	}
	for _, c := range rows {
		s.catalogs[c.ID] = c
	}
	return s, nil
}

// withCatalog is s with c added, or in the place of the catalog of its id.
func (s warehouseState) withCatalog(c model.Catalog) warehouseState {
	s.catalogs = maps.Clone(s.catalogs)
	s.catalogs[c.ID] = c
	return s
}

func (s warehouseState) withConnection(c model.CatalogConnection) warehouseState {
	s.connections = maps.Clone(s.connections)
	s.connections[c.ID] = c
	return s
}

// sharingRule is a rule two catalogs on one warehouse can break.
type sharingRule int

const (
	// registeredOnce comes first: it is the one a write that breaks both is
	// refused for.
	registeredOnce sharingRule = iota
	policiedAlone
)

// catalogPair is two catalogs that break a rule. For policiedAlone, catalog is
// the one with policies. The rule tells pairs apart: two registrations of one
// catalog from before the guard are not thereby an old pair for the policies.
type catalogPair struct {
	rule           sharingRule
	catalog, other model.UUID
}

// pairs returns every catalogPair of s. A disabled catalog serves nothing, so
// it counts only for its own policies: removing a catalog, which disables it,
// settles a pair, but its published policies still protect the warehouse.
func (s warehouseState) pairs() (map[catalogPair]bool, error) {
	on := map[warehouse][]model.UUID{}
	registrations := map[polarisCatalog][]model.UUID{}
	policied := map[model.UUID]bool{}
	for _, c := range s.catalogs {
		id, err := uuid.Parse(string(c.ID))
		if err != nil {
			return nil, fmt.Errorf("catalog %q: %w", c.ID, err)
		}
		policied[c.ID] = s.policied[id]
		if !c.Enabled && !policied[c.ID] {
			continue
		}
		conn := s.connections[c.ConnectionID]
		w, err := warehouseOf(conn, c.Warehouse)
		if err != nil {
			return nil, err
		}
		on[w] = append(on[w], c.ID)
		if c.Enabled && conn.Type == string(connections.KindPolaris) {
			registration, err := polarisCatalogOf(conn, w)
			if err != nil {
				return nil, err
			}
			registrations[registration] = append(registrations[registration], c.ID)
		}
	}
	out := map[catalogPair]bool{}
	add := func(rule sharingRule, sharing []model.UUID, first func(model.UUID) bool) {
		for _, a := range sharing {
			for _, b := range sharing {
				if a != b && first(a) {
					out[catalogPair{rule: rule, catalog: a, other: b}] = true
				}
			}
		}
	}
	for _, sharing := range registrations {
		add(registeredOnce, sharing, func(model.UUID) bool { return true })
	}
	for _, sharing := range on {
		add(policiedAlone, sharing, func(id model.UUID) bool { return policied[id] })
	}
	return out, nil
}

// SharedWarehouse is a catalog with data policies and another one on its
// warehouse, which reads the same data without them.
type SharedWarehouse struct {
	CatalogID, OtherID uuid.UUID
	Catalog, Other     string
}

// SharedWarehouses returns the catalogs that share a warehouse when those of
// policied are the ones with data policies, by the name of the policied catalog
// and then by the other's. It reads nothing when none has them.
func (r *DataPolicies) SharedWarehouses(ctx context.Context, policied map[uuid.UUID]bool) ([]SharedWarehouse, error) {
	if !slices.Contains(slices.Collect(maps.Values(policied)), true) {
		return nil, nil
	}
	state, err := readWarehouseState(r.db.WithContext(ctx), policied)
	if err != nil {
		return nil, err
	}
	pairs, err := state.pairs()
	if err != nil {
		return nil, err
	}
	var out []SharedWarehouse
	for p := range pairs {
		if p.rule != policiedAlone {
			continue
		}
		// pairs has parsed both ids.
		out = append(out, SharedWarehouse{
			CatalogID: uuid.MustParse(string(p.catalog)), OtherID: uuid.MustParse(string(p.other)),
			Catalog: string(state.catalogs[p.catalog].Name), Other: string(state.catalogs[p.other].Name),
		})
	}
	// A name is unique only in its connection.
	slices.SortFunc(out, func(a, b SharedWarehouse) int {
		return cmp.Or(cmp.Compare(a.Catalog, b.Catalog), cmp.Compare(a.Other, b.Other),
			bytes.Compare(a.CatalogID[:], b.CatalogID[:]), bytes.Compare(a.OtherID[:], b.OtherID[:]))
	})
	return out, nil
}

// newPairs returns the pairs of after that before does not have, by name. One
// that was there already must not stop an edit that leaves it as it is.
func newPairs(before, after warehouseState) ([]catalogPair, error) {
	had, err := before.pairs()
	if err != nil {
		return nil, err
	}
	has, err := after.pairs()
	if err != nil {
		return nil, err
	}
	maps.DeleteFunc(has, func(p catalogPair, _ bool) bool { return had[p] })
	name := func(id model.UUID) string { return string(after.catalogs[id].Name) }
	return slices.SortedFunc(maps.Keys(has), func(a, b catalogPair) int {
		return cmp.Or(cmp.Compare(a.rule, b.rule),
			cmp.Compare(name(a.catalog), name(b.catalog)), cmp.Compare(name(a.other), name(b.other)))
	}), nil
}

// requireOwnWarehouse fails when a write, which turns the state into change's
// result, would break a rule that the state did not already break: with a
// catalogs.AlreadyRegisteredError for a Polaris catalog registered twice, and
// with a datapolicy.SharedWarehouseError for a second catalog on the warehouse
// of one with published policies. written tells the catalogs it writes, so that
// the error names the other one. stored, if any, is the written catalog's row
// read under its lock, which is the state this write starts from: a disable
// takes no registration or pointer lock, so only the locks of the connection
// and the catalog order it with this write. The transaction holds the locks of
// lockPublishedPolicies.
func requireOwnWarehouse(tx *gorm.DB, stored *model.Catalog, written func(model.Catalog) bool, change func(warehouseState) warehouseState) error {
	policied, err := NewDataPolicies(tx).publishedCatalogs(tx.Statement.Context)
	if err != nil {
		return err
	}
	before, err := readWarehouseState(tx, policied)
	if err != nil {
		return err
	}
	if stored != nil {
		before = before.withCatalog(*stored)
	}
	after := change(before)
	pairs, err := newPairs(before, after)
	if err != nil || len(pairs) == 0 {
		return err
	}
	catalog, other := after.catalogs[pairs[0].catalog], after.catalogs[pairs[0].other]
	if !written(catalog) {
		catalog, other = other, catalog
	}
	if pairs[0].rule == registeredOnce {
		return &catalogs.AlreadyRegisteredError{Existing: string(other.Name)}
	}
	return &datapolicy.SharedWarehouseError{Catalog: string(catalog.Name), Other: string(other.Name)}
}

// requireCatalogOwnWarehouse is requireOwnWarehouse for a write that stores c
// in the place of stored, nil for a new catalog.
func requireCatalogOwnWarehouse(tx *gorm.DB, stored *model.Catalog, c model.Catalog) error {
	return requireOwnWarehouse(tx, stored,
		func(written model.Catalog) bool { return written.ID == c.ID },
		func(s warehouseState) warehouseState { return s.withCatalog(c) })
}

// requireConnectionOwnWarehouses is requireOwnWarehouse for a new address or
// config of a connection, which moves all its catalogs. It takes the locks.
func requireConnectionOwnWarehouses(tx *gorm.DB, id string, arg db.UpdateCatalogConnectionParams) error {
	if err := lockPublishedPolicies(tx); err != nil {
		return err
	}
	if err := lockConnection(tx, id); err != nil {
		return err
	}
	return requireOwnWarehouse(tx, nil,
		func(written model.Catalog) bool { return string(written.ConnectionID) == id },
		func(s warehouseState) warehouseState {
			conn := s.connections[model.UUID(id)]
			if arg.Url != nil {
				conn.URL = *arg.Url
			}
			if arg.Config != nil {
				conn.Config = jsonOrDefault(arg.Config)
			}
			return s.withConnection(conn)
		})
}

// requireFirstPoliciesAlone fails with a datapolicy.RefusedError when one of
// policied, which gets its first published policies, shares its warehouse. A
// catalog that is in published, the ones that have some already, is not
// refused: that would stop an admin from tightening them.
func requireFirstPoliciesAlone(tx *gorm.DB, published map[uuid.UUID]bool, policied []string) error {
	if len(policied) == 0 {
		return nil
	}
	next := make(map[uuid.UUID]bool, len(policied))
	first := false
	for _, key := range policied {
		id, err := uuid.Parse(key)
		if err != nil {
			return fmt.Errorf("datapolicy revision: catalog %q: %w", key, err)
		}
		next[id] = true
		first = first || !published[id]
	}
	if !first {
		return nil
	}
	before, err := readWarehouseState(tx, published)
	if err != nil {
		return err
	}
	after := before
	after.policied = next
	pairs, err := newPairs(before, after)
	if err != nil || len(pairs) == 0 {
		return err
	}
	refused := &datapolicy.RefusedError{}
	// No registration changes here, so every new pair is one of the policies.
	for _, p := range pairs {
		refused.Problems = append(refused.Problems, datapolicy.Problem{
			Code: datapolicy.ProblemWarehouseShared, Detail: string(after.catalogs[p.other].Name),
		})
	}
	return refused
}
