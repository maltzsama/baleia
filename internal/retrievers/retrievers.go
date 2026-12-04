// Package retrievers materializes a SQL definition into an Iceberg table on a
// cron schedule (#118). It validates definitions, destinations and schedules,
// stores retrievers and starts their refresh workflow. The caller checks
// access to the workspace.
package retrievers

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/execscope"
	"github.com/maltzsama/baleia/internal/policy"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/retrievers/schedule"
	"github.com/maltzsama/baleia/internal/temporal/workflows"
	"go.temporal.io/sdk/client"
)

// Retrievers stores retrievers; *repo.Repo implements it.
type Retrievers interface {
	ListRetrieversByWorkspace(ctx context.Context, workspaceID db.UUID) ([]db.Retriever, error)
	GetRetrieverByID(ctx context.Context, arg db.GetRetrieverByIDParams) (db.Retriever, error)
	CreateRetriever(ctx context.Context, arg db.CreateRetrieverParams) (db.Retriever, error)
	UpdateRetriever(ctx context.Context, arg db.UpdateRetrieverParams) (db.Retriever, error)
	DeleteRetriever(ctx context.Context, arg db.DeleteRetrieverParams) (int64, error)
}

// Refreshes reads refresh runs; *repo.Repo implements it.
type Refreshes interface {
	ListRetrieverRefreshHistory(ctx context.Context, arg db.ListRetrieverRefreshHistoryParams) ([]db.RetrieverRefreshHistory, error)
	LatestRetrieverRefresh(ctx context.Context, retrieverID db.UUID) (db.LatestRetrieverRefreshRow, error)
}

// Destinations reads where a retriever can write; *repo.Repo implements it.
type Destinations interface {
	ListRetrieverDestinations(ctx context.Context, workspaceID db.UUID) ([]db.ListRetrieverDestinationsRow, error)
	ListWorkspaceTargets(ctx context.Context, workspaceID db.UUID) ([]db.ListWorkspaceTargetsRow, error)
	GetBinding(ctx context.Context, id db.UUID) (db.CatalogBinding, error)
	GetCatalogByID(ctx context.Context, id db.UUID) (db.Catalog, error)
	GetEngineByID(ctx context.Context, id db.UUID) (db.Engine, error)
	// GetMetadataTableByName finds a live table of the stored metadata by its
	// natural key; db.ErrNoRows when there is none.
	GetMetadataTableByName(ctx context.Context, arg db.GetMetadataTableByNameParams) (db.UUID, error)
}

// Store is every read and write the service needs.
type Store interface {
	Retrievers
	Refreshes
	Destinations
}

// Workflows starts Temporal workflows; client.Client implements it.
type Workflows interface {
	ExecuteWorkflow(ctx context.Context, options client.StartWorkflowOptions, workflow any, args ...any) (client.WorkflowRun, error)
}

// Engines finds the engine behind a binding; the engine manager implements it.
type Engines interface {
	Get(ctx context.Context, engineID db.UUID) (queryengine.Engine, error)
}

var (
	// ErrNotFound: no retriever has this id in the workspace.
	ErrNotFound = errors.New("retrievers: not found")
	// ErrRefreshNotSupported: only full refresh exists in v1.
	ErrRefreshNotSupported = errors.New("only 'full' refresh is supported in v1; 'incremental' requires a separate design")
	// ErrDestinationNotEligible: the destination is not an active Iceberg
	// binding on a federated engine that the workspace may write to.
	ErrDestinationNotEligible = errors.New("the destination must be an active Iceberg binding, granted to the workspace, on a federated engine")
	// ErrDestinationTableExists: the destination table is already listed in the
	// catalog's metadata and the request did not confirm replacing it.
	ErrDestinationTableExists = errors.New("the destination table already exists: the first refresh replaces it, so confirm that to continue")
	// ErrBindingNotFound: the destination binding is gone.
	ErrBindingNotFound = errors.New("retrievers: binding not found")
	// ErrEngineUnavailable: the destination engine cannot be reached.
	ErrEngineUnavailable = errors.New("the destination engine is not available")
	// ErrExplainNotSupported: the engine cannot explain the definition.
	ErrExplainNotSupported = errors.New("this engine cannot explain the definition")
)

// InvalidError is a rejected field, with the message the client sees. Field is
// the request field to mark ("definition_sql", "dest_table", ...), empty when
// the rejection is about the request as a whole.
type InvalidError struct{ Msg, Field, Code string }

func (e *InvalidError) Error() string { return e.Msg }

func invalid(field string, err error) error {
	code := "invalid_format"
	switch {
	case errors.Is(err, errNotSingleStatement):
		code = "single_statement"
	case errors.Is(err, errNotSelect), errors.Is(err, errCatalogDDL):
		code = "select_only"
	}
	return &InvalidError{Msg: err.Error(), Field: field, Code: code}
}

// What is wrong with a definition, told apart so the form can say it in the
// person's language (#1269).
var (
	errNotSingleStatement = errors.New("definition_sql must be exactly one statement")
	errNotSelect          = errors.New("definition_sql must start with SELECT or WITH")
	errCatalogDDL         = errors.New("catalog management is not allowed in a retriever definition")
)

// FullRefresh is the only refresh type in v1.
const FullRefresh = "full"

// TaskQueue is the worker queue the refresh workflow runs on.
const TaskQueue = "baleia-task-queue"

// Service manages retrievers.
type Service struct {
	store     Store
	workflows Workflows
	engines   Engines
	// trino splits definitions: retrievers refresh on the default Trino engine.
	trino dialect.Dialect
}

// New builds the service; trino is the Trino dialect.
func New(store Store, workflows Workflows, engines Engines, trino dialect.Dialect) *Service {
	return &Service{store: store, workflows: workflows, engines: engines, trino: trino}
}

// List returns the workspace's retrievers.
func (s *Service) List(ctx context.Context, ws db.UUID) ([]db.Retriever, error) {
	return s.store.ListRetrieversByWorkspace(ctx, ws)
}

// Get returns one retriever of the workspace.
func (s *Service) Get(ctx context.Context, ws, id db.UUID) (db.Retriever, error) {
	r, err := s.store.GetRetrieverByID(ctx, db.GetRetrieverByIDParams{WorkspaceID: ws, ID: id})
	if errors.Is(err, db.ErrNoRows) {
		return db.Retriever{}, ErrNotFound
	}
	return r, err
}

// Draft is a retriever to create. The destination is a binding id or, for
// legacy clients, a catalog name.
type Draft struct {
	Name          string
	DefinitionSQL string
	DestBindingID *db.UUID
	DestCatalog   string
	DestNamespace string
	DestTable     string
	CronSchedule  string
	// RefreshType defaults to FullRefresh.
	RefreshType string
	// ConfirmReplace accepts that the first refresh replaces a destination
	// table the metadata already lists (#1269).
	ConfirmReplace bool
}

// Create validates and stores a retriever created by createdBy, scheduled
// for the next run of its cron.
func (s *Service) Create(ctx context.Context, ws, createdBy db.UUID, in Draft) (db.Retriever, error) {
	for _, f := range []struct{ value, name string }{
		{in.DestNamespace, "dest_namespace"},
		{in.DestTable, "dest_table"},
	} {
		if err := ValidateIdentifier(f.value, f.name); err != nil {
			return db.Retriever{}, invalid(f.name, err)
		}
	}
	if err := s.ValidateDefinition(in.DefinitionSQL); err != nil {
		return db.Retriever{}, invalid("definition_sql", err)
	}
	refreshType := in.RefreshType
	if refreshType == "" {
		refreshType = FullRefresh
	}
	if refreshType != FullRefresh {
		return db.Retriever{}, ErrRefreshNotSupported
	}
	dest, err := s.resolveDestination(ctx, ws, in.DestBindingID, in.DestCatalog)
	if err != nil {
		return db.Retriever{}, err
	}
	sched, loc, err := schedule.Parse(in.CronSchedule)
	if err != nil {
		return db.Retriever{}, invalid("cron_schedule", err)
	}
	if !in.ConfirmReplace {
		if err := s.requireNewTable(ctx, dest, in.DestNamespace, in.DestTable); err != nil {
			return db.Retriever{}, err
		}
	}
	return s.store.CreateRetriever(ctx, db.CreateRetrieverParams{
		WorkspaceID:   ws,
		CreatedBy:     createdBy,
		Name:          in.Name,
		DefinitionSql: in.DefinitionSQL,
		DestCatalog:   dest.EngineCatalogName,
		DestNamespace: in.DestNamespace,
		DestTable:     in.DestTable,
		DestBindingID: dest.BindingID,
		CronSchedule:  in.CronSchedule,
		RefreshType:   refreshType,
		NextRefreshAt: db.Timestamptz{Time: sched.Next(time.Now().In(loc)), Valid: true},
	})
}

// Change is a partial update; nil fields keep their value.
type Change struct {
	Name          *string
	DefinitionSQL *string
	DestBindingID *db.UUID
	DestNamespace *string
	DestTable     *string
	CronSchedule  *string
	RefreshType   *string
	Status        *string
	// ConfirmReplace is needed when the destination moves to a table the
	// metadata already lists.
	ConfirmReplace bool
}

// Update applies change to a retriever of the workspace. An edit with a
// valid destination clears a previous destination error.
func (s *Service) Update(ctx context.Context, ws, id db.UUID, change Change) (db.Retriever, error) {
	current, err := s.Get(ctx, ws, id)
	if err != nil {
		return db.Retriever{}, err
	}
	next := current
	pick := func(dst *string, src *string) {
		if src != nil {
			*dst = *src
		}
	}
	pick(&next.Name, change.Name)
	pick(&next.DefinitionSql, change.DefinitionSQL)
	pick(&next.DestNamespace, change.DestNamespace)
	pick(&next.DestTable, change.DestTable)
	pick(&next.CronSchedule, change.CronSchedule)
	pick(&next.RefreshType, change.RefreshType)
	pick(&next.Status, change.Status)
	if change.DestBindingID != nil {
		next.DestBindingID = *change.DestBindingID
	}

	if next.RefreshType != FullRefresh {
		return db.Retriever{}, ErrRefreshNotSupported
	}
	if err := s.ValidateDefinition(next.DefinitionSql); err != nil {
		return db.Retriever{}, invalid("definition_sql", err)
	}
	if err := ValidateIdentifier(next.DestNamespace, "dest_namespace"); err != nil {
		return db.Retriever{}, invalid("dest_namespace", err)
	}
	if err := ValidateIdentifier(next.DestTable, "dest_table"); err != nil {
		return db.Retriever{}, invalid("dest_table", err)
	}
	// The current binding first, then the legacy catalog name.
	var dest db.ListRetrieverDestinationsRow
	if next.DestBindingID.Valid {
		dest, err = s.resolveDestination(ctx, ws, &next.DestBindingID, "")
	} else {
		dest, err = s.resolveDestination(ctx, ws, nil, current.DestCatalog)
	}
	if err != nil {
		return db.Retriever{}, err
	}
	sched, loc, err := schedule.Parse(next.CronSchedule)
	if err != nil {
		return db.Retriever{}, invalid("cron_schedule", err)
	}
	// Only a changed destination is a new table to replace: the retriever's own
	// table, written by its earlier refreshes, is expected to be there.
	moved := next.DestBindingID != current.DestBindingID ||
		!strings.EqualFold(next.DestNamespace, current.DestNamespace) ||
		!strings.EqualFold(next.DestTable, current.DestTable)
	if moved && !change.ConfirmReplace {
		if err := s.requireNewTable(ctx, dest, next.DestNamespace, next.DestTable); err != nil {
			return db.Retriever{}, err
		}
	}
	if next.Status == "error" {
		next.Status = "active"
	}
	return s.store.UpdateRetriever(ctx, db.UpdateRetrieverParams{
		WorkspaceID:   ws,
		ID:            id,
		Name:          next.Name,
		DefinitionSql: next.DefinitionSql,
		DestCatalog:   dest.EngineCatalogName,
		DestNamespace: next.DestNamespace,
		DestTable:     next.DestTable,
		DestBindingID: dest.BindingID,
		CronSchedule:  next.CronSchedule,
		RefreshType:   next.RefreshType,
		Status:        next.Status,
		ErrorCode:     nil,
		NextRefreshAt: db.Timestamptz{Time: sched.Next(time.Now().In(loc)), Valid: true},
	})
}

// requireNewTable refuses a destination the catalog's stored metadata already
// lists as a live table: a refresh replaces it. The metadata is the last sync,
// so this is a guard against the common mistake, not a lock. The engines that
// run a refresh fold unquoted names to lower case, so DAILY and daily are one
// table: both spellings are looked up.
func (s *Service) requireNewTable(ctx context.Context, dest db.ListRetrieverDestinationsRow, namespace, table string) error {
	spellings := [][2]string{{namespace, table}}
	if folded := [2]string{strings.ToLower(namespace), strings.ToLower(table)}; folded != spellings[0] {
		spellings = append(spellings, folded)
	}
	for _, spelling := range spellings {
		_, err := s.store.GetMetadataTableByName(ctx, db.GetMetadataTableByNameParams{
			CatalogID: dest.CatalogID, Namespace: []string{spelling[0]}, Name: spelling[1],
		})
		switch {
		case errors.Is(err, db.ErrNoRows):
			continue
		case err != nil:
			return err
		}
		return ErrDestinationTableExists
	}
	return nil
}

// Delete removes a retriever of the workspace.
func (s *Service) Delete(ctx context.Context, ws, id db.UUID) error {
	n, err := s.store.DeleteRetriever(ctx, db.DeleteRetrieverParams{WorkspaceID: ws, ID: id})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Refresh starts a refresh of a retriever of the workspace now. An empty
// refreshType uses the retriever's own.
func (s *Service) Refresh(ctx context.Context, ws, id db.UUID, refreshType string) error {
	r, err := s.Get(ctx, ws, id)
	if err != nil {
		return err
	}
	if refreshType == "" {
		refreshType = r.RefreshType
	}
	if refreshType != FullRefresh {
		return ErrRefreshNotSupported
	}
	runID := fmt.Sprintf("%x-%s", id.Bytes, time.Now().Format("20060102150405"))
	_, err = s.workflows.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: "retriever-refresh-" + runID, TaskQueue: TaskQueue},
		workflows.RetrieverRefreshWorkflow, uuid.UUID(r.ID.Bytes).String(), refreshType)
	return err
}

// HistoryLimit is how many refresh runs History returns.
const HistoryLimit = 50

// History returns the latest refresh runs of a retriever of the workspace;
// a retriever of another workspace is ErrNotFound.
func (s *Service) History(ctx context.Context, ws, id db.UUID) ([]db.RetrieverRefreshHistory, error) {
	if _, err := s.Get(ctx, ws, id); err != nil {
		return nil, err
	}
	return s.store.ListRetrieverRefreshHistory(ctx, db.ListRetrieverRefreshHistoryParams{RetrieverID: id, Limit: HistoryLimit})
}

// LastRefreshStatus is the status of the latest refresh run, if any.
func (s *Service) LastRefreshStatus(ctx context.Context, id db.UUID) (string, bool) {
	latest, err := s.store.LatestRetrieverRefresh(ctx, id)
	if err != nil {
		return "", false
	}
	return latest.Status, true
}

// Destinations lists where the workspace's retrievers can write.
func (s *Service) Destinations(ctx context.Context, ws db.UUID) ([]db.ListRetrieverDestinationsRow, error) {
	return s.store.ListRetrieverDestinations(ctx, ws)
}

// Destination is the binding, catalog and engine a retriever writes to.
type Destination struct {
	Binding db.CatalogBinding
	Catalog db.Catalog
	Engine  db.Engine
}

// DestinationOf loads a retriever's destination; false when the binding,
// its catalog or its engine is gone.
func (s *Service) DestinationOf(ctx context.Context, bindingID db.UUID) (Destination, bool) {
	binding, err := s.store.GetBinding(ctx, bindingID)
	if err != nil {
		return Destination{}, false
	}
	catalog, err := s.store.GetCatalogByID(ctx, binding.CatalogID)
	if err != nil {
		return Destination{}, false
	}
	engine, err := s.store.GetEngineByID(ctx, binding.EngineID)
	if err != nil {
		return Destination{}, false
	}
	return Destination{Binding: binding, Catalog: catalog, Engine: engine}, true
}

// resolveDestination picks the destination by binding id or, for legacy
// clients, by catalog name, among those the workspace may write to.
func (s *Service) resolveDestination(ctx context.Context, ws db.UUID, bindingID *db.UUID, catalogName string) (db.ListRetrieverDestinationsRow, error) {
	rows, err := s.store.ListRetrieverDestinations(ctx, ws)
	if err != nil {
		return db.ListRetrieverDestinationsRow{}, err
	}
	for _, row := range rows {
		switch {
		case bindingID != nil && row.BindingID.Bytes == bindingID.Bytes,
			bindingID == nil && catalogName != "" && (row.EngineCatalogName == catalogName || row.CatalogName == catalogName):
			return row, nil
		}
	}
	return db.ListRetrieverDestinationsRow{}, ErrDestinationNotEligible
}

// Validate checks a definition and explains it on the destination engine in
// a read-only session as identity, the caller's engine user and Baleia
// principal (#118, #648). An engine rejection is an *InvalidError.
func (s *Service) Validate(ctx context.Context, ws, bindingID db.UUID, definition string, identity queryengine.Identity) error {
	if err := s.ValidateDefinition(definition); err != nil {
		return invalid("definition_sql", err)
	}
	if _, err := s.resolveDestination(ctx, ws, &bindingID, ""); err != nil {
		return err
	}
	if s.engines == nil {
		return errors.New("retriever validation: no engine registry")
	}
	binding, err := s.store.GetBinding(ctx, bindingID)
	if errors.Is(err, db.ErrNoRows) {
		return ErrBindingNotFound
	}
	if err != nil {
		return err
	}
	eng, err := s.engines.Get(ctx, binding.EngineID)
	if err != nil {
		return ErrEngineUnavailable
	}
	explained, supported := eng.Dialect().ExplainSQL(definition)
	if !supported {
		return ErrExplainNotSupported
	}
	vctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if _, err := queryengine.CollectStrings(vctx, eng, queryengine.SessionSpec{
		ReadOnly: true,
		Catalog:  binding.EngineCatalogName,
		Identity: identity,
		Tags:     queryengine.Tags{Source: "retriever-validate"},
		// The workspace's catalog scope on the destination engine (ADR 0018 §5).
		AllowedCatalogsSource: execscope.For(s.store, ws, binding.EngineID),
	}, explained, 1); err != nil {
		return invalid("definition_sql", err)
	}
	return nil
}

var identifier = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// ValidateIdentifier checks a destination identifier (namespace or table)
// before it is quoted into SQL. v1 restricts it to the shape the UI needs.
func ValidateIdentifier(value, field string) error {
	if value == "" {
		return fmt.Errorf("%s is required", field)
	}
	if !identifier.MatchString(value) {
		return fmt.Errorf("%s must match ^[a-zA-Z_][a-zA-Z0-9_]*$", field)
	}
	return nil
}

// ValidateDefinition requires exactly one SELECT/WITH statement and rejects
// catalog DDL.
func (s *Service) ValidateDefinition(def string) error {
	stmts, err := s.trino.SplitStatements(def)
	if err != nil {
		return fmt.Errorf("definition_sql: %w", err)
	}
	if len(stmts) != 1 {
		return errNotSingleStatement
	}
	if policy.IsCatalogDDL(stmts[0]) {
		return errCatalogDDL
	}
	// The first word, whatever whitespace follows it: editors break the line
	// after SELECT.
	if first := strings.Fields(stmts[0]); len(first) == 0 ||
		!strings.EqualFold(first[0], "select") && !strings.EqualFold(first[0], "with") {
		return errNotSelect
	}
	return nil
}
