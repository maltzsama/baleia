package activities

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/execscope"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/retrievers/schedule"
	"github.com/maltzsama/baleia/internal/trinoidentity"
	"github.com/robfig/cron"
	"go.temporal.io/sdk/activity"
)

// RetrieverDue is one retriever the dispatcher must start a refresh for.
type RetrieverDue struct {
	ID                string
	NextRefreshAtUnix int64
}

type RetrieverDispatchParams struct{}

// RetrieverDispatch lists retrievers whose next run is due. It is the single
// pass the retriever-scheduler Temporal Schedule drives.
func RetrieverDispatch(ctx context.Context, params RetrieverDispatchParams) ([]RetrieverDue, error) {
	return defaultActivities.retrieverDispatch(ctx)
}

func (a *Activities) retrieverDispatch(ctx context.Context) ([]RetrieverDue, error) {
	due, err := a.store.ListRetrieversDue(ctx)
	if err != nil {
		return nil, fmt.Errorf("list due retrievers: %w", err)
	}

	out := make([]RetrieverDue, 0, len(due))
	for _, r := range due {
		d := RetrieverDue{ID: r.ID.String()}
		if r.NextRefreshAt.Valid {
			d.NextRefreshAtUnix = r.NextRefreshAt.Time.Unix()
		}
		out = append(out, d)
	}
	return out, nil
}

type AdvanceRetrieverScheduleParams struct {
	RetrieverID string
}

// AdvanceRetrieverSchedule computes the next run from the retriever's cron and
// stores it, so a long refresh does not cause a burst of runs once it finishes.
func AdvanceRetrieverSchedule(ctx context.Context, params AdvanceRetrieverScheduleParams) error {
	return defaultActivities.advanceRetrieverSchedule(ctx, params)
}

func (a *Activities) advanceRetrieverSchedule(ctx context.Context, params AdvanceRetrieverScheduleParams) error {
	var retrieverID db.UUID
	if err := retrieverID.Scan(params.RetrieverID); err != nil {
		return err
	}

	retriever, err := a.store.GetRetrieverForRefresh(ctx, retrieverID)
	if err != nil {
		return fmt.Errorf("get retriever: %w", err)
	}

	loc, clean := schedule.Location(retriever.CronSchedule)
	schedule, err := cron.ParseStandard(clean)
	if err != nil {
		return fmt.Errorf("parse cron %q: %w", retriever.CronSchedule, err)
	}
	next := schedule.Next(time.Now().In(loc))

	return a.store.AdvanceRetrieverSchedule(ctx, db.AdvanceRetrieverScheduleParams{
		ID:            retrieverID,
		NextRefreshAt: db.Timestamptz{Time: next, Valid: true},
	})
}

type RetrieverRefreshParams struct {
	RetrieverID string
	RefreshType string
}

func RetrieverRefresh(ctx context.Context, params RetrieverRefreshParams) error {
	return defaultActivities.retrieverRefresh(ctx, params)
}

func (a *Activities) retrieverRefresh(ctx context.Context, params RetrieverRefreshParams) error {
	logger := activity.GetLogger(ctx)

	var retrieverID db.UUID
	if err := retrieverID.Scan(params.RetrieverID); err != nil {
		return err
	}

	retriever, err := a.store.GetRetrieverForRefresh(ctx, retrieverID)
	if err != nil {
		return fmt.Errorf("get retriever: %w", err)
	}

	// Record the run as started before executing; any failure after this point
	// is reflected by the failed-status update below (or Temporal retries with
	// MaximumAttempts=1, leaving a visible running row).
	history, err := a.store.CreateRetrieverRefreshHistory(ctx, db.CreateRetrieverRefreshHistoryParams{
		RetrieverID:        retrieverID,
		TemporalWorkflowID: activity.GetInfo(ctx).WorkflowExecution.ID,
		RefreshType:        params.RefreshType,
		Status:             "running",
	})
	if err != nil {
		return fmt.Errorf("create refresh history: %w", err)
	}

	// v1 refresh: one atomic statement replaced under a new Iceberg snapshot.
	// The binding names the engine that runs it and the catalog to write.
	var eng queryengine.Engine
	var engineID db.UUID
	destCatalog := retriever.DestCatalog
	if retriever.DestBindingID.Valid {
		binding, err := a.store.GetBinding(ctx, retriever.DestBindingID)
		if err != nil {
			return a.failRefresh(ctx, retrieverID, history.ID, fmt.Errorf("retriever %s: destination binding unavailable: %w", retriever.ID, err))
		}
		destCatalog = binding.EngineCatalogName
		engineID = binding.EngineID
		eng, err = a.engines.Get(ctx, binding.EngineID)
		if err != nil {
			return a.failRefresh(ctx, retrieverID, history.ID, fmt.Errorf("retriever %s: destination engine unavailable: %w", retriever.ID, err))
		}
	} else {
		row, err := a.store.GetDefaultTrinoEngine(ctx)
		if errors.Is(err, db.ErrNoRows) {
			return a.failRefresh(ctx, retrieverID, history.ID, fmt.Errorf("retriever %s: %w", retriever.ID, errNoDefaultDestination))
		}
		if err != nil {
			return a.failRefresh(ctx, retrieverID, history.ID, fmt.Errorf("retriever %s: default engine unavailable: %w", retriever.ID, err))
		}
		engineID = row.Engine.ID
		var err2 error
		eng, err2 = a.engines.DefaultTrino(ctx)
		if err2 != nil {
			return a.failRefresh(ctx, retrieverID, history.ID, fmt.Errorf("retriever %s: %w", retriever.ID, err2))
		}
	}
	if err := a.checkRetrieverWithheld(ctx, retriever, engineID, destCatalog); err != nil {
		return a.failRefresh(ctx, retrieverID, history.ID, fmt.Errorf("retriever %s: %w", retriever.ID, err))
	}
	sql, err := buildRefreshSQL(eng.Dialect(), destCatalog, retriever.DestNamespace, retriever.DestTable, retriever.DefinitionSql)
	if err != nil {
		return a.failRefresh(ctx, retrieverID, history.ID, fmt.Errorf("retriever %s has an invalid destination: %w", retriever.ID, err))
	}
	logger.Info("refreshing retriever", "sql", sql)

	start := time.Now()
	// Heartbeats let a long refresh receive cancellation and never be re-run.
	var lastBeat time.Time
	cb := queryengine.Callbacks{OnProgress: func(queryengine.Progress) {
		now := time.Now()
		if now.Sub(lastBeat) >= heartbeatInterval {
			lastBeat = now
			activity.RecordHeartbeat(ctx)
		}
	}}

	// The refresh runs as the retriever owner, never the service identity. An
	// owner that no longer exists fails the run and flips the retriever to
	// 'error' without executing anything.
	mode := ""
	if a.cfg != nil {
		mode = a.cfg.TrinoUserIdentity
	}
	var result [][]string
	identity, idErr := trinoidentity.For(ctx, a.store, mode, retriever.CreatedBy)
	if idErr != nil {
		err = fmt.Errorf("retriever owner unavailable: %w", idErr)
	} else {
		spec := queryengine.SessionSpec{
			Catalog: destCatalog,
			Schema:  []string{retriever.DestNamespace},
			// The owner's identity-provider token, when they have one, so
			// the catalog manager authorizes the refresh as them (#648).
			Identity: queryengine.Identity{UserID: identity, Principal: uuidStr(retriever.CreatedBy)},
			Tags:     queryengine.Tags{Source: "retriever"},
			// The owner's workspace catalog scope on the destination engine
			// (ADR 0018 §5).
			AllowedCatalogsSource: execscope.For(a.store, retriever.WorkspaceID, engineID),
		}
		result, err = queryengine.CollectStringsWith(ctx, eng, spec, sql, retrieverMaxResultRows, cb)
	}
	durationMs := time.Since(start).Milliseconds()

	status := "finished"
	var rowsProcessed *int64
	var errorMsg *string
	var errorCode *string
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		status = "failed"
		msg := err.Error()
		errorMsg = &msg
		code := retrieverErrorCode(err)
		errorCode = &code
	} else {
		n := rowsWritten(result)
		rowsProcessed = &n
	}

	// A failed refresh flips the retriever to 'error' (the schema only allows
	// active/paused/error); the dispatcher leaves failed retrievers alone until
	// the owner edits them.
	retrieverStatus := "active"
	if errorMsg != nil {
		retrieverStatus = "error"
	}
	if err := a.store.UpdateRetrieverAfterRefresh(ctx, db.UpdateRetrieverAfterRefreshParams{
		ID:        retrieverID,
		Status:    retrieverStatus,
		ErrorCode: errorCode,
	}); err != nil {
		return fmt.Errorf("update retriever after refresh: %w", err)
	}

	if err := a.store.UpdateRetrieverRefreshHistory(ctx, db.UpdateRetrieverRefreshHistoryParams{
		ID:            history.ID,
		Status:        status,
		RowsProcessed: rowsProcessed,
		DurationMs:    &durationMs,
		ErrorMessage:  errorMsg,
		ErrorCode:     errorCode,
	}); err != nil {
		return fmt.Errorf("update refresh history: %w", err)
	}

	if errorMsg != nil {
		return fmt.Errorf("refresh failed: %s", *errorMsg)
	}
	return nil
}

// failRefresh records a failed run before returning: the retriever flips to
// 'error' and the history row created as 'running' becomes 'failed', so a
// binding/engine lookup failure never leaves the run stuck as running.
func (a *Activities) failRefresh(ctx context.Context, retrieverID, historyID db.UUID, err error) error {
	msg := err.Error()
	code := retrieverErrorCode(err)
	if uerr := a.store.UpdateRetrieverAfterRefresh(ctx, db.UpdateRetrieverAfterRefreshParams{
		ID:        retrieverID,
		Status:    "error",
		ErrorCode: &code,
	}); uerr != nil {
		return fmt.Errorf("update retriever after refresh: %w", uerr)
	}
	if uerr := a.store.UpdateRetrieverRefreshHistory(ctx, db.UpdateRetrieverRefreshHistoryParams{
		ID:           historyID,
		Status:       "failed",
		ErrorMessage: &msg,
		ErrorCode:    &code,
	}); uerr != nil {
		return fmt.Errorf("update refresh history: %w", uerr)
	}
	return fmt.Errorf("refresh failed: %s", msg)
}

// errNoDefaultDestination is what a retriever without a destination binding
// fails with where no default Trino engine exists.
var errNoDefaultDestination = queryengine.NewError(queryengine.CodeUnavailable, "trino", "",
	"it has no destination binding and no default Trino engine exists: choose a destination catalog")

// errRetrieverWithheld refuses a refresh whose destination catalog is withheld
// from its engine (ADR 0033), before a session is opened.
var errRetrieverWithheld = queryengine.NewError(queryengine.CodeDataPoliciesUnenforced, "baleia", "",
	"the destination catalog is withheld from its engine because it does not apply the data policies")

// checkRetrieverWithheld reports whether the retriever's destination is
// withheld from its engine for data policies.
func (a *Activities) checkRetrieverWithheld(ctx context.Context, retriever db.Retriever, engineID db.UUID, catalog string) error {
	rows, err := a.store.ListWorkspaceTargets(ctx, retriever.WorkspaceID)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.EngineID.Bytes != engineID.Bytes || !row.BindingEnabled || !row.EngineEnabled || !row.CatalogEnabled {
			continue
		}
		if retriever.DestBindingID.Valid {
			if row.BindingID.Bytes != retriever.DestBindingID.Bytes {
				continue
			}
		} else if row.EngineCatalogName != catalog && row.CatalogName != catalog {
			continue
		}
		if row.PolicyWithheld {
			return errRetrieverWithheld
		}
		return nil
	}
	return nil
}

// retrieverMaxResultRows bounds what a refresh statement may return: a CREATE
// TABLE AS answers with one row.
const retrieverMaxResultRows = 1000

// rowsWritten returns the number of rows a CREATE TABLE AS wrote: Trino answers
// with one row holding that count. It falls back to the result's row count for
// any other shape.
func rowsWritten(rows [][]string) int64 {
	if len(rows) == 1 && len(rows[0]) == 1 {
		if n, err := strconv.ParseInt(rows[0][0], 10, 64); err == nil {
			return n
		}
	}
	return int64(len(rows))
}

// buildRefreshSQL renders the atomic full-refresh statement
// `CREATE OR REPLACE TABLE <dest> AS <definition>` with each identifier
// double-quoted. The definition is a single SELECT/WITH validated at create.
func buildRefreshSQL(d queryengine.Dialect, catalog, namespace, table, definition string) (string, error) {
	dest, err := d.QualifiedName(catalog, namespace, table)
	if err != nil {
		return "", err
	}
	def := strings.TrimSuffix(strings.TrimSpace(definition), ";")
	return fmt.Sprintf("CREATE OR REPLACE TABLE %s AS %s", dest, def), nil
}

// retrieverErrorCode maps a refresh failure to the typed code stored on the
// retriever and its history (#118).
func retrieverErrorCode(err error) string {
	var qe *queryengine.Error
	if errors.As(err, &qe) && qe.Code != "" {
		return string(qe.Code)
	}
	return "refresh_failed"
}

// uuidStr renders a valid id as its UUID string, "" otherwise.
func uuidStr(id db.UUID) string {
	if !id.Valid {
		return ""
	}
	return uuid.UUID(id.Bytes).String()
}
