package api

import (
	"context"
	"time"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/resultview"
	"github.com/maltzsama/baleia/internal/retrievers"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/workbench/executions"
	"github.com/maltzsama/baleia/internal/workbench/folders"
	"github.com/maltzsama/baleia/internal/workbench/savedqueries"
	"github.com/maltzsama/baleia/internal/wsticket"
)

// QueryHandlers serves the query editor, saved queries, results and retrievers (#365).
type QueryHandlers struct {
	*core
	// wsTickets issues the single-use WebSocket tickets (#26); the WS handler
	// shares this store.
	wsTickets *wsticket.Store
	// folders organizes saved queries in a space.
	folders *folders.Service
	// saved manages saved queries; writes go through content (#34).
	saved *savedqueries.Service
	// executions runs SQL through the execution workflow and reads the runs.
	executions *executions.Service
	// retrievers materializes definitions on a schedule (#118).
	retrievers *retrievers.Service
	// resultViews keeps the sorted, filtered and searched views of stored results, so
	// the pages of one view and its export read the result once (#1203). Nil
	// keeps nothing.
	resultViews *resultview.Cache
	// favorites keeps what each person marked in a workspace (#1213).
	favorites favoriteStore
}

// newQueryHandlers builds the group; a nil ticket store builds one.
func newQueryHandlers(c *core, tickets *wsticket.Store) *QueryHandlers {
	if tickets == nil {
		tickets = wsticket.New()
	}
	// Retrievers refresh on the default Trino engine. A nil registry (some
	// tests) must reach the services as a nil interface, not a typed nil.
	var (
		trino    dialect.Dialect
		dialects executions.Dialects
	)
	if c.dialects != nil {
		trino, _ = c.dialects.Get(dialect.Trino)
		dialects = c.dialects
	}
	// The workbench runs on the GORM store when it is configured (#770); the
	// sqlc querier stays as the seam for fixtures without a store.
	var (
		folderStore    folders.Store      = c.queries
		savedStore     savedqueries.Store = c.queries
		executionStore executions.Store   = c.queries
		retrieverStore retrievers.Store   = c.queries
		folderTx       folders.Tx
	)
	if c.store != nil {
		r := repo.New(c.store)
		folderStore, savedStore, executionStore, retrieverStore = r, r, r, r
		folderTx = r.TxFolders
	} else {
		folderTx = func(ctx context.Context, fn func(folders.Mover) error) error {
			return c.inTx(ctx, func(q db.Querier) error { return fn(q) })
		}
	}
	var favorites favoriteStore = noFavorites{}
	if c.store != nil {
		favorites = repo.New(c.store)
	}
	f := folders.New(folderStore, folderTx)
	return &QueryHandlers{
		core:        c,
		wsTickets:   tickets,
		resultViews: resultview.NewCache(16, 4, 5*time.Minute),
		folders:     f,
		favorites:   favorites,
		saved:       savedqueries.NewService(savedStore, f, c.contentService()),
		retrievers:  retrievers.New(retrieverStore, c.temporalClient, c.engines, trino),
		executions: executions.New(executionStore, c.temporalClient, c.engines, dialects, executions.Config{
			StatementTimeout: c.settings.Execution.StatementTimeout,
			ExecutionTimeout: c.settings.Execution.ExecutionTimeout,
			WorkloadEnabled:  c.settings.Execution.WorkloadEnabled,
			Logger:           c.logger,
		}),
	}
}
