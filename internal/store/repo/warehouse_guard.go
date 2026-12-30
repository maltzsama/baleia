package repo

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/store/model"
	"gorm.io/gorm"
)

// A catalog with published data policies is alone on its warehouse (ADR 0033):
// a second one would read the same tables without them. Every write that could
// put two catalogs on one warehouse locks the published pointer first, before
// any other lock or read of its transaction, and so does a publish. One of two
// that overlap therefore sees what the other committed, also on MySQL and
// MariaDB, whose snapshot starts at the first plain read.
//
// While nothing was ever published there is no pointer to lock. The API and the
// worker publish an empty revision at startup, before anyone can write a policy.
// The first publication inserts the pointer before it locks anything else.

// lockPublishedPolicies locks the published pointer until the transaction ends.
func lockPublishedPolicies(tx *gorm.DB) error {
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

func warehouseOf(conn model.CatalogConnection, name *string) (warehouse, error) {
	var config map[string]any
	if len(conn.Config) > 0 {
		if err := json.Unmarshal([]byte(conn.Config), &config); err != nil {
			return warehouse{}, fmt.Errorf("read the config of connection %s: %w", conn.ID, err)
		}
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

// warehouseState is what decides which catalogs share a warehouse.
type warehouseState struct {
	connections map[model.UUID]model.CatalogConnection
	catalogs    map[model.UUID]model.Catalog
	policied    map[uuid.UUID]bool
}

func readWarehouseState(tx *gorm.DB, policied map[uuid.UUID]bool) (warehouseState, error) {
	var connections []model.CatalogConnection
	if err := tx.Select("id", "type", "url", "config").Find(&connections).Error; err != nil {
		return warehouseState{}, err
	}
	var catalogs []model.Catalog
	if err := tx.Select("id", "name", "connection_id", "warehouse", "enabled").
		Where("origin = ?", "source").Find(&catalogs).Error; err != nil {
		return warehouseState{}, err
	}
	s := warehouseState{
		connections: make(map[model.UUID]model.CatalogConnection, len(connections)),
		catalogs:    make(map[model.UUID]model.Catalog, len(catalogs)),
		policied:    policied,
	}
	for _, c := range connections {
		s.connections[c.ID] = c
	}
	for _, c := range catalogs {
		s.catalogs[c.ID] = c
	}
	return s, nil
}

// catalogPair is a catalog with policies and another one on its warehouse.
type catalogPair struct{ policied, other model.UUID }

// pairs returns every catalogPair of s. A disabled catalog serves nothing, so
// it counts only for its own policies: removing a catalog, which disables it,
// settles a pair, but its published policies still protect the warehouse.
func (s warehouseState) pairs() (map[catalogPair]bool, error) {
	on := map[warehouse][]model.UUID{}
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
		w, err := warehouseOf(s.connections[c.ConnectionID], c.Warehouse)
		if err != nil {
			return nil, err
		}
		on[w] = append(on[w], c.ID)
	}
	out := map[catalogPair]bool{}
	for _, sharing := range on {
		for _, a := range sharing {
			for _, b := range sharing {
				if a != b && policied[a] {
					out[catalogPair{policied: a, other: b}] = true
				}
			}
		}
	}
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
		return cmp.Or(cmp.Compare(name(a.policied), name(b.policied)), cmp.Compare(name(a.other), name(b.other)))
	}), nil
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
	for _, p := range pairs {
		refused.Problems = append(refused.Problems, datapolicy.Problem{
			Code: datapolicy.ProblemWarehouseShared, Detail: string(after.catalogs[p.other].Name),
		})
	}
	return refused
}
