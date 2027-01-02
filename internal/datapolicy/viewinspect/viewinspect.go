// Package viewinspect reads the views of every catalog bound to an engine that
// enforces data policies, for the SECURITY DEFINER checks (ADR 0028).
package viewinspect

import (
	"context"
	"errors"
	"fmt"

	"github.com/maltzsama/baleia/internal/catalogs"
	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/connections/providers"
	"github.com/maltzsama/baleia/internal/crypto"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/datapolicy/viewsql"
	"github.com/maltzsama/baleia/internal/db"
)

// viewConnectors are the Trino connectors that can hold Trino views: a catalog
// bound through one must have views Baleia can read before any policy is
// published (ADR 0028, fail closed).
var viewConnectors = map[string]bool{"iceberg": true, "hive": true, "delta_lake": true, "memory": true}

// Inspect reads the views of every catalog bound to an engine that enforces
// data policies. A catalog bound through a connector that holds Trino views,
// whose views Baleia cannot read, is listed as uninspectable: publishing
// refuses it (fail closed).
func Inspect(ctx context.Context, queries db.Querier, registry *connections.Registry, keyring *crypto.Keyring) (datapolicy.ViewInspection, error) {
	engines, err := queries.ListEngines(ctx)
	if err != nil {
		return datapolicy.ViewInspection{}, err
	}
	names := map[db.UUID][]string{}
	viewCapable := map[db.UUID]bool{}
	var order []db.UUID
	for _, eng := range engines {
		if !datapolicy.Enforced(eng) {
			continue
		}
		bindings, err := queries.ListBindingsByEngine(ctx, eng.ID)
		if err != nil {
			return datapolicy.ViewInspection{}, err
		}
		for _, b := range bindings {
			if _, seen := names[b.CatalogID]; !seen {
				order = append(order, b.CatalogID)
			}
			names[b.CatalogID] = append(names[b.CatalogID], b.EngineCatalogName)
			if b.Connector == nil || viewConnectors[*b.Connector] {
				viewCapable[b.CatalogID] = true
			}
		}
	}
	var out datapolicy.ViewInspection
	for _, catalogID := range order {
		views, readable, err := catalogViews(ctx, queries, registry, keyring, catalogID, names[catalogID])
		if err != nil {
			return datapolicy.ViewInspection{}, err
		}
		if !readable {
			if viewCapable[catalogID] {
				out.Uninspectable = append(out.Uninspectable, names[catalogID]...)
			}
			continue
		}
		out.Views = append(out.Views, views...)
	}
	return out, nil
}

// catalogViews reads every view of a catalog through its connection, or
// reports that its views cannot be read.
func catalogViews(ctx context.Context, queries db.Querier, registry *connections.Registry, keyring *crypto.Keyring, catalogID db.UUID, names []string) ([]datapolicy.CatalogView, bool, error) {
	cat, err := queries.GetCatalogByID(ctx, catalogID)
	if err != nil {
		return nil, false, err
	}
	if cat.Origin != "source" {
		return nil, false, nil
	}
	conn, err := queries.GetCatalogConnectionByID(ctx, cat.ConnectionID)
	if err != nil {
		return nil, false, err
	}
	provider, err := registry.Get(connections.Kind(conn.Type))
	if err != nil {
		return nil, false, nil //nolint:nilerr // an unknown kind is a catalog whose views cannot be read
	}
	if _, rest := provider.(connections.IcebergRESTEndpoint); !rest {
		return nil, false, nil
	}
	plain, err := catalogs.OpenCredentials(conn, keyring)
	if err != nil {
		return nil, false, err
	}
	cfg, err := providers.FromStored(registry, provider.Kind(), conn.ID, conn.Url, conn.Config, plain)
	if err != nil {
		return nil, false, err
	}
	reader, err := provider.OpenMetadata(ctx, cfg)
	if err != nil {
		return nil, false, fmt.Errorf("open the catalog manager of %s: %w", cat.Name, err)
	}
	defer func() { _ = reader.Close() }()
	vr, ok := reader.(connections.ViewReader)
	if !ok {
		return nil, false, nil
	}
	ref := catalogSourceRef(cat)
	var out []datapolicy.CatalogView
	var walk func(parent connections.Namespace) error
	walk = func(parent connections.Namespace) error {
		namespaces, err := reader.ListNamespaces(ctx, ref, parent)
		if err != nil {
			return err
		}
		for _, ns := range namespaces {
			viewNames, err := vr.ListViews(ctx, ref, ns)
			if err != nil {
				return err
			}
			for _, name := range viewNames {
				v, err := vr.LoadView(ctx, ref, ns, name)
				if errors.Is(err, connections.ErrViewOtherDialect) {
					continue // Trino cannot run it, so it shows nobody the table
				}
				if err != nil {
					return err
				}
				out = append(out, viewsql.Resolve(names, v))
			}
			if err := walk(ns); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(nil); err != nil {
		return nil, false, fmt.Errorf("read the views of %s: %w", cat.Name, err)
	}
	return out, true, nil
}

// catalogSourceRef is the catalog's name inside its connection.
func catalogSourceRef(c db.Catalog) string {
	if c.SourceRef != nil && *c.SourceRef != "" {
		return *c.SourceRef
	}
	if c.Warehouse != nil && *c.Warehouse != "" {
		return *c.Warehouse
	}
	return c.Name
}
