package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/execscope"
	"github.com/maltzsama/baleia/internal/queryengine"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// Iceberg snapshots of a table (#1215): listed and turned into an earlier-
// version query through the binding's engine, run as the caller. The engine's
// own access control decides whether the table may be read, so the data
// policies (row filters, column masks) and the catalog manager's grants apply
// exactly as they do to a query. Nothing here uses a service identity.

const (
	snapshotDefaultLimit = 25
	snapshotMaxLimit     = 100
	// snapshotMaxRefs bounds the branches and tags read; a table with more
	// is cut, never listed whole.
	snapshotMaxRefs = 1000
	// snapshotReadTimeout bounds each metadata read.
	snapshotReadTimeout = 30 * time.Second
)

// snapshotSummaryKeys are the summary entries shown: file counts and sizes.
// Record counts are left out on purpose: under a row filter they would give
// away how many rows the caller may not see. Anything else the writer put in
// the summary (engine versions, query ids, application ids) stays out too.
var snapshotSummaryKeys = map[string]bool{
	"added-data-files":        true,
	"deleted-data-files":      true,
	"total-data-files":        true,
	"added-delete-files":      true,
	"removed-delete-files":    true,
	"total-delete-files":      true,
	"added-files-size":        true,
	"removed-files-size":      true,
	"total-files-size":        true,
	"changed-partition-count": true,
}

// snapshotRead is one table's snapshot access through one binding.
type snapshotRead struct {
	engine queryengine.Engine
	reader queryengine.IcebergSnapshotReader
	target queryengine.Target
	table  db.GetGrantedMetadataTableRow
	path   []string
	spec   queryengine.SessionSpec
}

// snapshotFailure is how a read ends without a result: a not-found or a 422.
type snapshotFailure struct {
	notFound bool
	code     ErrorCode
	message  string
}

// snapshotRows runs one metadata read; tests replace it.
func (h *CatalogHandlers) snapshotRows(ctx context.Context, eng queryengine.Engine, spec queryengine.SessionSpec, sql string, maxRows int64) ([][]string, error) {
	if h.rowReader != nil {
		return h.rowReader(ctx, eng, spec, sql, maxRows)
	}
	return queryengine.CollectStringsWith(ctx, eng, spec, sql, maxRows, queryengine.Callbacks{})
}

// snapshotTable finds the table among the workspace's granted catalogs: one
// outside them is not found, as for every metadata read.
func (h *CatalogHandlers) snapshotTable(ctx context.Context, ws db.UUID, tableID openapi_types.UUID) (db.GetGrantedMetadataTableRow, *snapshotFailure, error) {
	table, err := h.queries.GetGrantedMetadataTable(ctx, db.GetGrantedMetadataTableParams{
		WorkspaceID: ws, TableID: db.UUID{Bytes: tableID, Valid: true},
	})
	if errors.Is(err, db.ErrNoRows) {
		return table, &snapshotFailure{notFound: true, code: ErrorCodeNotFound, message: "table not found"}, nil
	}
	return table, nil, err
}

// snapshotTargetFailure maps a target resolution error to a failure; ok is
// false when err is not one.
func snapshotTargetFailure(err error) (*snapshotFailure, bool) {
	te, ok := asTargetError(err)
	if !ok {
		return nil, false
	}
	return &snapshotFailure{notFound: te.notFound, code: te.code, message: te.message}, true
}

// openSnapshotRead resolves what a read needs from the table and the target
// the caller resolved for it, and refuses what cannot be read: a binding of
// another catalog (404), an engine without a snapshot log or a catalog that is
// not Iceberg (422 not_supported).
func (h *CatalogHandlers) openSnapshotRead(ctx context.Context, ws db.UUID, table db.GetGrantedMetadataTableRow, target queryengine.Target) (*snapshotRead, *snapshotFailure, error) {
	// ResolveTarget ignores catalog_id when binding_id is set.
	if target.CatalogID != table.CatalogID {
		return nil, &snapshotFailure{notFound: true, code: ErrorCodeNotFound, message: "binding not found"}, nil
	}
	if h.engines == nil {
		return nil, &snapshotFailure{code: ErrorCodeEngineUnavailable, message: "no engine is available"}, nil
	}
	engine, err := h.engines.Get(ctx, target.EngineID)
	if err != nil {
		return nil, &snapshotFailure{code: ErrorCodeEngineUnavailable, message: "the engine is not available"}, nil
	}
	reader, ok := queryengine.As[queryengine.IcebergSnapshotReader](engine)
	if !ok || !engine.Capabilities().SupportsTimeTravel {
		return nil, &snapshotFailure{code: ErrorCodeNotSupported, message: "the binding's engine cannot read snapshots"}, nil
	}
	iceberg, err := h.icebergCatalog(ctx, table.CatalogID)
	if err != nil {
		return nil, nil, err
	}
	if !iceberg {
		return nil, &snapshotFailure{code: ErrorCodeNotSupported, message: "snapshots are listed for Iceberg tables only"}, nil
	}
	// The read is the caller's: there is no service identity to fall back on.
	caller := callerID(ctx)
	if !caller.Valid {
		return nil, &snapshotFailure{code: ErrorCodePermissionDenied, message: "snapshots are read as a user"}, nil
	}
	trinoUser, err := h.trinoIdentityFor(ctx, caller)
	if err != nil {
		return nil, nil, err
	}
	path := append(append([]string{target.EngineCatalog}, table.Namespace...), table.Name)
	return &snapshotRead{
		engine: engine, reader: reader, target: target, table: table, path: path,
		spec: queryengine.SessionSpec{
			Catalog: target.EngineCatalog, Schema: table.Namespace,
			Identity: queryengine.Identity{UserID: trinoUser, Principal: idString(caller)},
			ReadOnly: true,
			Tags:     queryengine.Tags{Source: "snapshots", RequestID: middleware.GetReqID(ctx)},
			// The caller's workspace catalog scope (ADR 0018 §5), re-resolved
			// per statement by the engine.
			AllowedCatalogsSource: execscope.For(h.queries, ws, target.EngineID),
		},
	}, nil, nil
}

// icebergCatalog tells whether the catalog is one whose tables are Iceberg:
// the same catalogs that get table health.
func (h *CatalogHandlers) icebergCatalog(ctx context.Context, id db.UUID) (bool, error) {
	catalogs, err := h.queries.ListTableHealthCatalogs(ctx, h.connections.TableHealthKinds(), h.connections.EngineTableHealthKinds())
	if err != nil {
		return false, err
	}
	for _, c := range catalogs {
		if c.ID == id {
			return true, nil
		}
	}
	return false, nil
}

// read runs one statement as the caller and maps what the engine says to a
// failure the API can return: it never passes a native message through.
func (r *snapshotRead) read(ctx context.Context, h *CatalogHandlers, sql string, maxRows int64) ([][]string, *snapshotFailure) {
	rctx, cancel := context.WithTimeout(ctx, snapshotReadTimeout)
	defer cancel()
	rows, err := h.snapshotRows(rctx, r.engine, r.spec, sql, maxRows)
	if err == nil {
		return rows, nil
	}
	switch queryengine.CodeOf(err) {
	case queryengine.CodePermission:
		return nil, &snapshotFailure{code: ErrorCodePermissionDenied, message: "the engine does not let you read this table"}
	case queryengine.CodeNotFound:
		// The table has no snapshot log: it is not an Iceberg table here.
		return nil, &snapshotFailure{code: ErrorCodeNotSupported, message: "the table has no snapshot log"}
	case queryengine.CodeTimeout, queryengine.CodeCancelled:
		return nil, &snapshotFailure{code: ErrorCodeTimeout, message: "reading the snapshots took too long"}
	case queryengine.CodeUnavailable:
		return nil, &snapshotFailure{code: ErrorCodeEngineUnavailable, message: "the engine is not available"}
	case queryengine.CodeUserSignInRequired, queryengine.CodeUserTokenExpired,
		queryengine.CodeUserTokenClientMismatch, queryengine.CodeUserTokenUnsupported:
		// Not a 401: the person's Baleia session is fine.
		return nil, &snapshotFailure{code: ErrorCode(queryengine.CodeOf(err)), message: "the engine does not accept your sign-in"}
	}
	return nil, &snapshotFailure{code: ErrorCodeEngineError, message: "the engine could not read the snapshots"}
}

// ListTableSnapshots — GET /workspaces/{id}/metadata/tables/{table_id}/snapshots
func (h *CatalogHandlers) ListTableSnapshots(ctx context.Context, request ListTableSnapshotsRequestObject) (ListTableSnapshotsResponseObject, error) {
	limit := snapshotDefaultLimit
	if l := request.Params.Limit; l != nil {
		limit = min(max(*l, 1), snapshotMaxLimit)
	}
	var after *queryengine.IcebergSnapshotKey
	if c := request.Params.Cursor; c != nil && *c != "" {
		key, ok := decodeSnapshotCursor(*c)
		if !ok {
			return ListTableSnapshots422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "invalid cursor")}, nil
		}
		after = &key
	}
	ws, nf, err := h.metadataWorkspace(ctx, request.Id)
	if err != nil {
		return nil, err
	}
	if nf {
		return ListTableSnapshots404JSONResponse{NotFoundJSONResponse: metadataNotFound("workspace not found")}, nil
	}
	workspace, err := h.access.Workspace(ctx, ws)
	if err != nil {
		return nil, err
	}
	table, fail, err := h.snapshotTable(ctx, ws, request.TableId)
	if err != nil {
		return nil, err
	}
	var read *snapshotRead
	if fail == nil {
		catalog := openapi_types.UUID(table.CatalogID.Bytes)
		target, terr := h.ResolveTarget(ctx, workspace, &TargetRequest{CatalogId: &catalog, BindingId: request.Params.BindingId})
		if f, ok := snapshotTargetFailure(terr); ok {
			fail = f
		} else if terr != nil {
			return nil, terr
		} else if read, fail, err = h.openSnapshotRead(ctx, ws, table, target); err != nil {
			return nil, err
		}
	}
	if fail != nil {
		if fail.notFound {
			return ListTableSnapshots404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: fail.code, Message: fail.message}}, nil
		}
		return ListTableSnapshots422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(fail.code, fail.message)}, nil
	}
	stmts, err := read.reader.IcebergSnapshotStatements(read.path, queryengine.IcebergSnapshotPage{Limit: limit + 1, After: after, MaxRefs: snapshotMaxRefs})
	if err != nil {
		return ListTableSnapshots422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeInvalidIdentifier, "the table name cannot be used in a query")}, nil
	}
	snapRows, fail := read.read(ctx, h, stmts.Snapshots, int64(limit+1))
	if fail != nil {
		return ListTableSnapshots422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(fail.code, fail.message)}, nil
	}
	refRows, fail := read.read(ctx, h, stmts.Refs, snapshotMaxRefs)
	if fail != nil {
		return ListTableSnapshots422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(fail.code, fail.message)}, nil
	}

	refsBySnapshot, main := snapshotRefs(refRows)
	out := ListTableSnapshots200JSONResponse{Data: make([]TableSnapshot, 0, min(len(snapRows), limit))}
	var last queryengine.IcebergSnapshotKey
	for i, row := range snapRows {
		if i == limit {
			out.NextCursor = encodeSnapshotCursor(last)
			break
		}
		snap, key, ok := snapshotFromRow(row)
		if !ok {
			return ListTableSnapshots422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeEngineError, "the engine returned a snapshot Baleia cannot read")}, nil
		}
		snap.Current = main != "" && snap.SnapshotId == main
		snap.Refs = refsBySnapshot[snap.SnapshotId]
		if snap.Refs == nil {
			snap.Refs = []TableSnapshotRef{}
		}
		last = key
		out.Data = append(out.Data, snap)
	}
	bindingID := openapi_types.UUID(read.target.BindingID.Bytes)
	out.BindingId = &bindingID
	return out, nil
}

// GetTableSnapshotQuery — GET …/snapshots/{snapshot_id}/query
func (h *CatalogHandlers) GetTableSnapshotQuery(ctx context.Context, request GetTableSnapshotQueryRequestObject) (GetTableSnapshotQueryResponseObject, error) {
	id, err := strconv.ParseInt(request.SnapshotId, 10, 64)
	if err != nil {
		return GetTableSnapshotQuery422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "invalid snapshot id")}, nil
	}
	ws, nf, err := h.metadataWorkspace(ctx, request.Id)
	if err != nil {
		return nil, err
	}
	if nf {
		return GetTableSnapshotQuery404JSONResponse{NotFoundJSONResponse: metadataNotFound("workspace not found")}, nil
	}
	workspace, err := h.access.Workspace(ctx, ws)
	if err != nil {
		return nil, err
	}
	table, fail, err := h.snapshotTable(ctx, ws, request.TableId)
	if err != nil {
		return nil, err
	}
	var read *snapshotRead
	if fail == nil {
		catalog := openapi_types.UUID(table.CatalogID.Bytes)
		target, terr := h.ResolveTarget(ctx, workspace, &TargetRequest{CatalogId: &catalog, BindingId: request.Params.BindingId})
		if f, ok := snapshotTargetFailure(terr); ok {
			fail = f
		} else if terr != nil {
			return nil, terr
		} else if read, fail, err = h.openSnapshotRead(ctx, ws, table, target); err != nil {
			return nil, err
		}
	}
	if fail != nil {
		if fail.notFound {
			return GetTableSnapshotQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: fail.code, Message: fail.message}}, nil
		}
		return GetTableSnapshotQuery422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(fail.code, fail.message)}, nil
	}
	stmts, err := read.reader.IcebergSnapshotStatements(read.path, queryengine.IcebergSnapshotPage{Limit: 1, ID: &id, MaxRefs: 1})
	if err != nil {
		return GetTableSnapshotQuery422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeInvalidIdentifier, "the table name cannot be used in a query")}, nil
	}
	// The snapshot is looked up as the caller before the query is offered: one
	// that was expired after the list was read is a clear error here, not a
	// failed run later.
	rows, fail := read.read(ctx, h, stmts.Snapshots, 1)
	if fail != nil {
		return GetTableSnapshotQuery422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(fail.code, fail.message)}, nil
	}
	if len(rows) == 0 {
		return GetTableSnapshotQuery404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{
			Code: ErrorCodeSnapshotExpired, Message: "the snapshot no longer exists: it was expired",
		}}, nil
	}
	qualified, err := read.engine.Dialect().Qualify(read.target.EngineCatalog, read.table.Namespace, read.table.Name)
	if err != nil {
		return GetTableSnapshotQuery422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeInvalidIdentifier, "the table name cannot be used in a query")}, nil
	}
	return GetTableSnapshotQuery200JSONResponse{
		SnapshotId: strconv.FormatInt(id, 10),
		Sql:        read.reader.TimeTravelSQL(qualified, id),
		BindingId:  openapi_types.UUID(read.target.BindingID.Bytes),
	}, nil
}

// snapshotFromRow reads one row of IcebergSnapshotSQL.Snapshots.
func snapshotFromRow(row []string) (TableSnapshot, queryengine.IcebergSnapshotKey, bool) {
	if len(row) < 5 {
		return TableSnapshot{}, queryengine.IcebergSnapshotKey{}, false
	}
	id, err := strconv.ParseInt(row[0], 10, 64)
	if err != nil {
		return TableSnapshot{}, queryengine.IcebergSnapshotKey{}, false
	}
	ms, err := strconv.ParseInt(row[1], 10, 64)
	if err != nil {
		return TableSnapshot{}, queryengine.IcebergSnapshotKey{}, false
	}
	snap := TableSnapshot{
		SnapshotId:  strconv.FormatInt(id, 10),
		CommittedAt: time.UnixMilli(ms).UTC(),
		Summary:     snapshotSummary(row[4]),
	}
	if row[2] != "" {
		op := row[2]
		snap.Operation = &op
	}
	if row[3] != "" {
		parent := row[3]
		snap.ParentSnapshotId = &parent
	}
	return snap, queryengine.IcebergSnapshotKey{CommittedMs: ms, SnapshotID: id}, true
}

// snapshotSummary keeps the allow-listed entries of the summary JSON object.
// A summary that is not an object of strings is shown as empty.
func snapshotSummary(raw string) map[string]string {
	out := map[string]string{}
	if raw == "" {
		return out
	}
	var all map[string]string
	if err := json.Unmarshal([]byte(raw), &all); err != nil {
		return out
	}
	for k, v := range all {
		if snapshotSummaryKeys[k] {
			out[k] = v
		}
	}
	return out
}

// snapshotRefs groups the branches and tags by the snapshot they point at and
// returns the snapshot the main branch points at ("" when it has none).
func snapshotRefs(rows [][]string) (map[string][]TableSnapshotRef, string) {
	by := map[string][]TableSnapshotRef{}
	main := ""
	for _, row := range rows {
		if len(row) < 3 || row[0] == "" {
			continue
		}
		var kind TableSnapshotRefType
		switch strings.ToUpper(row[1]) {
		case "BRANCH":
			kind = Branch
		case "TAG":
			kind = Tag
		default:
			continue
		}
		id, err := strconv.ParseInt(row[2], 10, 64)
		if err != nil {
			continue
		}
		key := strconv.FormatInt(id, 10)
		by[key] = append(by[key], TableSnapshotRef{Name: row[0], Type: kind})
		if kind == Branch && row[0] == "main" {
			main = key
		}
	}
	return by, main
}

func encodeSnapshotCursor(k queryengine.IcebergSnapshotKey) *string {
	s := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d:%d", k.CommittedMs, k.SnapshotID)))
	return &s
}

func decodeSnapshotCursor(s string) (queryengine.IcebergSnapshotKey, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return queryengine.IcebergSnapshotKey{}, false
	}
	ms, id, ok := strings.Cut(string(raw), ":")
	if !ok {
		return queryengine.IcebergSnapshotKey{}, false
	}
	var key queryengine.IcebergSnapshotKey
	if key.CommittedMs, err = strconv.ParseInt(ms, 10, 64); err != nil {
		return queryengine.IcebergSnapshotKey{}, false
	}
	if key.SnapshotID, err = strconv.ParseInt(id, 10, 64); err != nil {
		return queryengine.IcebergSnapshotKey{}, false
	}
	return key, true
}
