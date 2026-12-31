package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/bindings"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
)

// Glue between the handlers and the binding lifecycle (#38): the catalog
// endpoints act on a catalog's primary binding (its managed binding on its
// Trino cluster's engine), the binding endpoints on any managed binding.

// lifecycleOn is the lifecycle of the bindings of one Trino engine.
func (h *CatalogHandlers) lifecycleOn(cluster db.TrinoCluster, eng db.Engine) bindings.Lifecycle {
	return bindings.Lifecycle{
		Store:        h.stores.lifecycle,
		Binder:       h.binder.WithStore(h.stores.registry),
		Engine:       bindings.EngineRef{ID: eng.ID, ClusterID: cluster.ID},
		ConnectionID: eng.ConnectionID,
		DDLTimeout:   h.ddlTimeout,
		OnDDL:        h.metrics.catalog.DDL,
	}
}

// catalogEngine is the Trino cluster and engine a catalog's Trino columns
// name.
func (h *core) catalogEngine(ctx context.Context, cat db.Catalog) (db.TrinoCluster, db.Engine, error) {
	cluster, err := h.topology.Cluster(ctx, cat.ClusterID)
	if err != nil {
		return db.TrinoCluster{}, db.Engine{}, err
	}
	if !cluster.EngineID.Valid {
		return db.TrinoCluster{}, db.Engine{}, errors.New("the catalog's Trino cluster has no engine")
	}
	eng, err := h.topology.Engine(ctx, cluster.EngineID)
	return cluster, eng, err
}

// observeTimeout bounds the observation that follows a procedure.
const observeTimeout = 10 * time.Second

// concurrentChange is the 409 for a binding that left the state a request
// expected.
func concurrentChange(b db.CatalogBinding) ConflictJSONResponse {
	msg := "the binding changed while this request ran; retry"
	if b.LifecycleState != "" {
		msg = "the binding is " + b.LifecycleState + "; retry when it settles"
	}
	return ConflictJSONResponse{Code: ErrorCodeConcurrentChange, Message: msg}
}

// notManaged is the 422 for catalogs Baleia does not manage (native and
// adopted catalogs belong to their engine).
func notManaged() UnprocessableEntityJSONResponse {
	return unprocessable(ErrorCodeCatalogNotManaged, "this catalog belongs to its engine; Baleia does not change it")
}

// observe records what the engine reports after a procedure; it never fails
// the request (the reconciler, #37, observes again).
func (h *core) observe(ctx context.Context, l bindings.Lifecycle) {
	// Bounded: it outlives a disconnected client, never a stuck engine.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), observeTimeout)
	defer cancel()
	if _, err := l.Observe(ctx); err != nil {
		h.logger.WarnContext(ctx, "observe engine catalogs", "engine", l.Engine.ID, "err", err)
	}
}

// bindingSyncStatus is the derived status of a binding (binding_status_v)
// and, when the engine refused to load an active binding's catalog or does not
// have it, the error code and message to show.
func (h *core) bindingSyncStatus(ctx context.Context, b db.CatalogBinding) (status, code, message string) {
	st, err := h.topology.BindingStatus(ctx, b.ID)
	if err != nil || st.SyncStatus == "" {
		return "pending", "", ""
	}
	switch {
	case st.NotOnEngine:
		return st.SyncStatus, catalogNotOnEngine, fmt.Sprintf("the engine has no catalog named %q: add it to SQE's catalog "+
			"configuration under this name, case included, and sync the binding", b.EngineCatalogName)
	case st.EngineError != "":
		return st.SyncStatus, engineLoadFailed, st.EngineError
	}
	return st.SyncStatus, "", ""
}

// Error codes of a binding's derived status.
const (
	engineLoadFailed   = "engine_load_failed"
	catalogNotOnEngine = "catalog_not_on_engine"
)

// catalogResponse is a catalog with its primary binding's status.
func (h *core) catalogResponse(ctx context.Context, cat db.Catalog, b db.CatalogBinding, version string) Catalog {
	c := dbCatalogToPublic(cat)
	if acts := h.catalogActions(ctx, cat.ID); acts != nil {
		c.AllowedActions = &acts
	}
	st, _, engineErr := h.bindingSyncStatus(ctx, b)
	status := CatalogSyncStatus(st)
	c.SyncStatus = &status
	c.SyncError = b.LastErrorMessage
	if engineErr != "" {
		c.SyncError = &engineErr
	}
	if version != "" && status == CatalogSyncStatusSynced {
		c.CatalogVersion = &version
	}
	h.metadataFreshness(ctx, cat.ID, &c)
	return c
}

// metadataFreshness fills a catalog's metadata sync fields from its latest
// passes (#17). A read error leaves them unset rather than failing the
// response.
func (h *core) metadataFreshness(ctx context.Context, id db.UUID, c *Catalog) {
	st, err := h.topology.SyncState(ctx, id)
	if err != nil {
		h.logger.WarnContext(ctx, "catalog metadata freshness", "err", err)
		return
	}
	status := CatalogMetadataSyncStatusNever
	if st.LastStatus != "" {
		status = CatalogMetadataSyncStatus(st.LastStatus)
	}
	c.MetadataSyncStatus = &status
	if st.LastStatus == "failed" && st.LastErrorCode != "" {
		code := st.LastErrorCode
		c.MetadataSyncErrorCode = &code
	}
	if st.SyncedAt.Valid {
		t := st.SyncedAt.Time
		c.MetadataSyncedAt = &t
	}
}

// bindingResponse is a binding with its derived status and lifecycle.
func (h *CatalogHandlers) bindingResponse(ctx context.Context, b db.CatalogBinding, version string) CatalogBinding {
	return h.bindingResponseWith(ctx, b, version, h.dataPolicies.PolicyWithheld)
}

// bindingResponses is bindingResponse for a list, which reads the published
// data policies at most once.
func (h *CatalogHandlers) bindingResponses(ctx context.Context, list []db.CatalogBinding) []CatalogBinding {
	var withheld func(uuid.UUID) bool
	read := func(ctx context.Context) func(uuid.UUID) bool {
		if withheld == nil {
			withheld = h.dataPolicies.PolicyWithheld(ctx)
		}
		return withheld
	}
	out := make([]CatalogBinding, 0, len(list))
	for _, b := range list {
		out = append(out, h.bindingResponseWith(ctx, b, "", read))
	}
	return out
}

// withheldFrom reports whether b's catalog is kept from its engine. With an
// external OPA every catalog is withheld from an engine that does not ask an
// OPA; otherwise only a catalog an engine that follows a connection (ADR 0032)
// does not apply is withheld. An engine that cannot be read is taken to follow
// a connection.
func (h *CatalogHandlers) withheldFrom(ctx context.Context, b db.CatalogBinding, engine db.Engine, engineErr error, read func(context.Context) func(uuid.UUID) bool) bool {
	if engineErr != nil {
		return read(ctx)(uuid.UUID(b.CatalogID.Bytes))
	}
	if h.settings.DataPolicy.External {
		return datapolicy.WithheldFromForeignOPA(engine.Class, datapolicy.Enforced(engine))
	}
	if engine.Class == "direct" {
		return false
	}
	if engine.CatalogConnectionID.Valid {
		return read(ctx)(uuid.UUID(b.CatalogID.Bytes))
	}
	if !engine.DataPolicies {
		return h.dataPolicies.PoliciedWithheld(ctx)(uuid.UUID(b.CatalogID.Bytes))
	}
	return false
}

func (h *CatalogHandlers) bindingResponseWith(ctx context.Context, b db.CatalogBinding, version string, read func(context.Context) func(uuid.UUID) bool) CatalogBinding {
	out := bindingToPublic(h.logger, b)
	// An engine that cannot be read is taken to follow a connection for what
	// is withheld, and not for what may be done.
	engine, err := h.topology.Engine(ctx, b.EngineID)
	follows := err == nil && engine.CatalogConnectionID.Valid
	if h.withheldFrom(ctx, b, engine, err, read) {
		reason := CatalogBindingWithheldReasonDataPolicies
		out.WithheldReason = &reason
	}
	if acts := h.catalogBindingActions(ctx, dbCatalogBindingRef{catalogID: b.CatalogID}); acts != nil {
		// The store keeps a binding per catalog of a followed connection, so
		// DeleteCatalogBinding refuses these.
		if follows {
			acts = slices.DeleteFunc(acts, func(a CatalogBindingAllowedAction) bool { return a == CatalogBindingAllowedActionDelete })
		}
		out.AllowedActions = &acts
	}
	st, code, message := h.bindingSyncStatus(ctx, b)
	status := CatalogBindingSyncStatus(st)
	out.SyncStatus = &status
	if code != "" {
		out.LastErrorCode, out.LastErrorMessage = &code, &message
	}
	if version != "" && status == CatalogBindingSyncStatusSynced {
		out.Version = &version
	}
	return out
}

// catalogWithStatus is a stored catalog with its primary binding's status,
// or the bare catalog when it has none (native catalogs).
func (h *core) catalogWithStatus(ctx context.Context, cat db.Catalog) Catalog {
	bare := func() Catalog {
		c := dbCatalogToPublic(cat)
		if acts := h.catalogActions(ctx, cat.ID); acts != nil {
			c.AllowedActions = &acts
		}
		h.metadataFreshness(ctx, cat.ID, &c)
		return c
	}
	if cat.Origin != "source" || !cat.ClusterID.Valid {
		return bare()
	}
	_, eng, err := h.catalogEngine(ctx, cat)
	if err != nil {
		return bare()
	}
	b, err := h.topology.ManagedBinding(ctx, cat.ID, eng.ID)
	if err != nil {
		return bare()
	}
	c := h.catalogResponse(ctx, cat, b, "")
	c.CatalogVersion = b.DesiredVersion
	return c
}
