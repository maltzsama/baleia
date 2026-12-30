package ws

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/realtime"
	"github.com/maltzsama/baleia/internal/temporal/workflows"
	"github.com/maltzsama/baleia/internal/workbench/resultaccess"
	"github.com/maltzsama/baleia/internal/wsticket"
	"go.temporal.io/sdk/client"
)

const (
	writeTimeout  = 10 * time.Second
	pingInterval  = 15 * time.Second
	pongTimeout   = 30 * time.Second
	pollInterval  = 1 * time.Second
	maxDuration   = 30 * time.Minute
	maxWriteRetry = 3
	// queueRefreshInterval re-derives a queued run's position from the
	// admission workflow; a position shift writes no execution row, so the
	// bus has no notification for it (ADR 0022).
	queueRefreshInterval = 10 * time.Second
)

var upgrader = websocket.Upgrader{
	CheckOrigin:     func(r *http.Request) bool { return true },
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
}

type Querier interface {
	// MayStream reports whether the user may read the execution of the
	// workspace now; false also when there is no such execution in it.
	MayStream(ctx context.Context, userID, workspaceID, executionID db.UUID) (bool, error)
	GetQueryExecutionByIDAndWorkspace(ctx context.Context, id db.UUID, workspaceID db.UUID) (QuerierQueryExecution, error)
	ListQueryStatementsByWorkspace(ctx context.Context, executionID db.UUID, workspaceID db.UUID) ([]QuerierQueryStatement, error)
}

type QuerierQueryExecution struct {
	ID          db.UUID
	WorkspaceID db.UUID
	// UserID is who ran it.
	UserID         db.UUID
	Status         string
	Sql            string
	RowsReturned   *int64
	DurationMs     *int64
	ErrorCode      *string
	StartedAt      db.Timestamptz
	TargetSnapshot []byte
	// Workload queue (#399).
	EngineID    db.UUID
	QueueClass  *string
	QueueReason *string
	QueuedAt    db.Timestamptz
	AdmittedAt  db.Timestamptz
	QueueWaitMs *int64
}

type QuerierQueryStatement struct {
	ID           db.UUID
	ExecutionID  db.UUID
	Position     int32
	Sql          string
	Status       string
	RowsReturned *int64
	DurationMs   *int64
	ErrorMessage *string
	ErrorCode    *string
	ResultSets   []byte
	Truncated    bool
	StartedAt    db.Timestamptz
	FinishedAt   db.Timestamptz
	UpdateCount  *int64
	ErrorLine    *int32
	ErrorColumn  *int32
}

type Handler struct {
	logger      *slog.Logger
	queries     Querier
	jwtSecret   string
	tickets     *wsticket.Store
	temporal    client.Client
	bus         *realtime.Client
	s3Endpoint  string
	s3AccessKey string
	s3SecretKey string
	s3Bucket    string
	s3UseSSL    bool
}

// SetTickets wires the shared single-use ticket store (#26).
func (h *Handler) SetTickets(store *wsticket.Store) { h.tickets = store }

// SetBus wires the shared bus (ADR 0022): with it the stream is event-driven,
// without it it keeps the per-connection poll.
func (h *Handler) SetBus(bus *realtime.Client) { h.bus = bus }

func New(logger *slog.Logger, queries Querier, jwtSecret string, temporal client.Client, s3Endpoint, s3AccessKey, s3SecretKey, s3Bucket string, s3UseSSL bool) *Handler {
	return &Handler{
		logger:      cmp.Or(logger, slog.New(slog.DiscardHandler)),
		queries:     queries,
		jwtSecret:   jwtSecret,
		tickets:     nil,
		temporal:    temporal,
		s3Endpoint:  s3Endpoint,
		s3AccessKey: s3AccessKey,
		s3SecretKey: s3SecretKey,
		s3Bucket:    s3Bucket,
		s3UseSSL:    s3UseSSL,
	}
}

// ExecutionSnapshot is the Execution shape the first event of a connection
// carries (only the fields the run panel needs).
type ExecutionSnapshot struct {
	ID           string          `json:"id"`
	WorkspaceID  string          `json:"workspace_id"`
	Status       string          `json:"status"`
	Sql          string          `json:"sql"`
	CreatedAt    string          `json:"created_at"`
	RowsReturned *int64          `json:"rows_returned,omitempty"`
	DurationMs   *int64          `json:"duration_ms,omitempty"`
	ErrorCode    *string         `json:"error_code,omitempty"`
	ReadOnly     bool            `json:"read_only"`
	Target       json.RawMessage `json:"target,omitempty"`
	Queue        *QueueSnapshot  `json:"queue,omitempty"`
}

// QueueSnapshot is the workload queue of a run (#399): its class, its position
// (only the caller's own) and how long it has waited.
type QueueSnapshot struct {
	Class      string  `json:"class"`
	Reason     *string `json:"reason,omitempty"`
	Position   int     `json:"position"`
	QueuedAt   string  `json:"queued_at"`
	AdmittedAt *string `json:"admitted_at,omitempty"`
	WaitMs     int64   `json:"wait_ms"`
}

// StatementSnapshot is one row of the snapshot and of a statement_status event.
type StatementSnapshot struct {
	ID           string  `json:"id"`
	ExecutionID  string  `json:"execution_id"`
	Position     int32   `json:"position"`
	Sql          string  `json:"sql"`
	Status       string  `json:"status"`
	ErrorCode    *string `json:"error_code,omitempty"`
	ErrorMessage *string `json:"error_message,omitempty"`
	RowsReturned *int64  `json:"rows_returned,omitempty"`
	ResultCount  int     `json:"result_count"`
	Truncated    bool    `json:"truncated"`
	DurationMs   *int64  `json:"duration_ms,omitempty"`
	StartedAt    *string `json:"started_at,omitempty"`
	FinishedAt   *string `json:"finished_at,omitempty"`
	UpdateCount  *int64  `json:"update_count,omitempty"`
	ErrorLine    *int32  `json:"error_line,omitempty"`
	ErrorColumn  *int32  `json:"error_column,omitempty"`
}

// WSEvent is one ExecutionEvent: snapshot, execution_status,
// statement_status or statement_progress (#111).
type WSEvent struct {
	Type         string              `json:"type"`
	ExecutionID  string              `json:"execution_id"`
	Seq          int64               `json:"seq"`
	TS           string              `json:"ts"`
	Execution    *ExecutionSnapshot  `json:"execution,omitempty"`
	Statements   []StatementSnapshot `json:"statements,omitempty"`
	Status       string              `json:"status,omitempty"`
	ErrorCode    *string             `json:"error_code,omitempty"`
	Position     *int                `json:"position,omitempty"`
	ErrorMessage *string             `json:"error_message,omitempty"`
	RowsReturned *int64              `json:"rows_returned,omitempty"`
	ResultCount  *int                `json:"result_count,omitempty"`
	Truncated    *bool               `json:"truncated,omitempty"`
	DurationMs   *int64              `json:"duration_ms,omitempty"`
	UpdateCount  *int64              `json:"update_count,omitempty"`
	ErrorLine    *int32              `json:"error_line,omitempty"`
	ErrorColumn  *int32              `json:"error_column,omitempty"`
	RowsSoFar    *int64              `json:"rows_so_far,omitempty"`
	Queue        *QueueSnapshot      `json:"queue,omitempty"`
}

func (h *Handler) StreamExecution(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("ticket")
	if token == "" {
		http.Error(w, "missing ticket", http.StatusUnauthorized)
		return
	}
	if h.tickets == nil {
		http.Error(w, "tickets are not configured", http.StatusUnauthorized)
		return
	}
	ticket, ok := h.tickets.Consume(token)
	if !ok {
		http.Error(w, "invalid or expired ticket", http.StatusUnauthorized)
		return
	}

	workspaceID := r.PathValue("id")
	executionID := r.PathValue("execution_id")
	// Canonicalize the execution id: the relay publishes the canonical form,
	// and an unbound ticket permits a non-canonical path.
	var execID db.UUID
	if err := execID.Scan(executionID); err != nil {
		http.Error(w, "invalid execution id", http.StatusBadRequest)
		return
	}
	executionID = uuidString(execID)
	if ticket.ExecutionID != "" && ticket.ExecutionID != executionID {
		http.Error(w, "ticket is for another execution", http.StatusUnauthorized)
		return
	}

	// Make the authenticated actor visible to the request-logging middleware,
	// which logs after this handler returns.
	auth.SetLogActor(r.Context(), ticket.UserID)

	var wsID db.UUID
	if err := wsID.Scan(workspaceID); err != nil {
		http.Error(w, "invalid workspace id", http.StatusBadRequest)
		return
	}

	var userID db.UUID
	if err := userID.Scan(ticket.UserID); err != nil {
		http.Error(w, "invalid user", http.StatusUnauthorized)
		return
	}

	// Decided before the upgrade, so nothing is sent otherwise. One answer for
	// an execution the user cannot read and one that is not there.
	allowed, err := h.queries.MayStream(r.Context(), userID, wsID, execID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "websocket: check execution access", "execution_id", executionID, "err", err)
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		return
	}
	if !allowed {
		http.Error(w, "execution not found", http.StatusNotFound)
		return
	}

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "websocket upgrade", "err", err)
		return
	}
	defer conn.Close()

	conn.SetReadDeadline(time.Now().Add(pongTimeout))
	conn.SetPongHandler(func(string) error {
		conn.SetReadDeadline(time.Now().Add(pongTimeout))
		return nil
	})

	ctx, cancel := context.WithTimeout(r.Context(), maxDuration)
	defer cancel()

	st := &streamState{viewer: userID}
	updates := make(chan struct{}, 1)
	wake := func() {
		select {
		case updates <- struct{}{}:
		default:
		}
	}

	// With the bus, a status change publishes a wake-up and the handler
	// re-reads the DB; without it, the per-connection poll remains.
	var pollC <-chan time.Time
	if !h.bus.Enabled() {
		pollTicker := time.NewTicker(pollInterval)
		defer pollTicker.Stop()
		pollC = pollTicker.C
	}
	var queueC <-chan time.Time
	if h.bus.Enabled() {
		queueTicker := time.NewTicker(queueRefreshInterval)
		defer queueTicker.Stop()
		queueC = queueTicker.C
	}

	pingTicker := time.NewTicker(pingInterval)
	defer pingTicker.Stop()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	if h.bus.Enabled() {
		unsubscribe := h.subscribe(ctx, "execution:"+executionID, wake)
		defer unsubscribe()
	}

	// Send the opening snapshot and learn the execution's engine for the queue
	// reconciliation. The subscription starts before it, so a change in
	// between is a queued wake-up, not a lost one.
	if !h.poll(ctx, conn, executionID, wsID, st) {
		return
	}

	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			sendExecutionStatus(h.logger, conn, executionID, &st.seq, "failed", strPtr("timeout"))
			return
		case <-pingTicker.C:
			conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		case <-pollC:
			if !h.poll(ctx, conn, executionID, wsID, st) {
				return
			}
		case <-updates:
			if !h.poll(ctx, conn, executionID, wsID, st) {
				return
			}
		case <-queueC:
			if st.lastStatus == "queued" && !h.refreshQueue(ctx, conn, executionID, st) {
				return
			}
		}
	}
}

// streamState is the per-connection diff the poll keeps between events.
type streamState struct {
	// viewer is the user the ticket was issued to.
	viewer         db.UUID
	lastStatus     string
	lastQueuePos   int
	seenStatements map[int32]string
	seq            int64
	execution      QuerierQueryExecution
}

// subscribe relays a bus channel into wake until it is canceled, reconnecting
// with a short backoff when the connection drops.
func (h *Handler) subscribe(ctx context.Context, channel string, wake func()) func() {
	cctx, cancel := context.WithCancel(ctx)
	go func() {
		for cctx.Err() == nil {
			err := h.bus.SubscribeError(cctx, channel, wake, func([]byte) { wake() })
			if cctx.Err() != nil {
				return
			}
			if err != nil {
				time.Sleep(time.Second)
			}
		}
	}()
	return cancel
}

// refreshQueue re-derives a queued run's position from the admission workflow
// without reading the database: the position changes when other runs leave the
// queue, which writes no row for this execution.
func (h *Handler) refreshQueue(ctx context.Context, conn *websocket.Conn, executionID string, st *streamState) bool {
	if !st.execution.EngineID.Valid || st.execution.QueueClass == nil {
		return true
	}
	queue := h.queueSnapshot(ctx, st.execution)
	if queue.Position == st.lastQueuePos {
		return true
	}
	st.lastQueuePos = queue.Position
	sendEvent(h.logger, conn, WSEvent{
		Type:        "queue_position",
		ExecutionID: executionID,
		Seq:         nextSeq(&st.seq),
		TS:          now(),
		Queue:       &queue,
	})
	return true
}

func (h *Handler) poll(ctx context.Context, conn *websocket.Conn, executionID string, workspaceID db.UUID, st *streamState) bool {
	var execID db.UUID
	execID.Scan(executionID)

	execution, err := h.queries.GetQueryExecutionByIDAndWorkspace(ctx, execID, workspaceID)
	if err != nil {
		sendExecutionStatus(h.logger, conn, executionID, &st.seq, "failed", strPtr("not_found"))
		return false
	}
	st.execution = execution

	// Without the statements this poll would report a run that has none, and
	// for a finished run nothing would follow: try again on the next one.
	statements, err := h.queries.ListQueryStatementsByWorkspace(ctx, execID, workspaceID)
	if err != nil {
		h.logger.WarnContext(ctx, "websocket: list statements", "execution_id", executionID, "err", err)
		return true
	}

	// The engine's error text can quote data values: only who ran the query
	// gets it. A ticket is only ever a person's.
	if !resultaccess.Runner(authz.Principal{UserID: st.viewer}, db.QueryExecution{UserID: execution.UserID}) {
		for i := range statements {
			statements[i].ErrorMessage = nil
		}
	}

	// The first message of every connection replaces the client state.
	if st.lastStatus == "" {
		snapshot := h.snapshot(ctx, execution)
		sendEvent(h.logger, conn, WSEvent{
			Type:        "snapshot",
			ExecutionID: executionID,
			Seq:         nextSeq(&st.seq),
			TS:          now(),
			Execution:   &snapshot,
			Statements:  statementSnapshots(statements),
		})
		st.seenStatements = make(map[int32]string, len(statements))
		for _, stmt := range statements {
			st.seenStatements[stmt.Position] = stmt.Status
		}
		st.lastStatus = execution.Status
		if execution.Status == "queued" {
			st.lastQueuePos = h.queuePosition(ctx, execution)
		}
		return !terminal(execution.Status)
	}

	for _, stmt := range statements {
		if st.seenStatements[stmt.Position] == stmt.Status {
			continue
		}
		st.seenStatements[stmt.Position] = stmt.Status
		snapshot := statementSnapshot(stmt)
		count := snapshot.ResultCount
		truncated := snapshot.Truncated
		sendEvent(h.logger, conn, WSEvent{
			Type:         "statement_status",
			ExecutionID:  executionID,
			Seq:          nextSeq(&st.seq),
			TS:           now(),
			Position:     intPtr(int(stmt.Position)),
			Status:       stmt.Status,
			ErrorCode:    stmt.ErrorCode,
			ErrorMessage: stmt.ErrorMessage,
			RowsReturned: stmt.RowsReturned,
			ResultCount:  &count,
			Truncated:    &truncated,
			DurationMs:   stmt.DurationMs,
			UpdateCount:  stmt.UpdateCount,
			ErrorLine:    stmt.ErrorLine,
			ErrorColumn:  stmt.ErrorColumn,
		})
	}

	// A queued run's position changes as earlier runs leave the queue; the
	// transition out of `queued` is its admission (#399).
	if execution.Status == "queued" {
		queue := h.queueSnapshot(ctx, execution)
		if st.lastQueuePos != queue.Position {
			st.lastQueuePos = queue.Position
			sendEvent(h.logger, conn, WSEvent{
				Type:        "queue_position",
				ExecutionID: executionID,
				Seq:         nextSeq(&st.seq),
				TS:          now(),
				Queue:       &queue,
			})
		}
	} else if st.lastStatus == "queued" && execution.Status == "running" {
		queue := h.queueSnapshot(ctx, execution)
		queue.Position = 0
		st.lastQueuePos = 0
		sendEvent(h.logger, conn, WSEvent{
			Type:        "admitted",
			ExecutionID: executionID,
			Seq:         nextSeq(&st.seq),
			TS:          now(),
			Queue:       &queue,
		})
	}

	if execution.Status != st.lastStatus {
		st.lastStatus = execution.Status
		sendExecutionStatus(h.logger, conn, executionID, &st.seq, execution.Status, execution.ErrorCode)
		if terminal(execution.Status) {
			return false
		}
	}
	return true
}

// snapshot is the execution shape the first event carries, with its queue when
// workload management classified it.
func (h *Handler) snapshot(ctx context.Context, e QuerierQueryExecution) ExecutionSnapshot {
	out := executionSnapshot(e)
	if e.QueueClass != nil {
		q := h.queueSnapshot(ctx, e)
		out.Queue = &q
	}
	return out
}

// queueSnapshot renders the run's queue, including its position while it waits.
func (h *Handler) queueSnapshot(ctx context.Context, e QuerierQueryExecution) QueueSnapshot {
	out := QueueSnapshot{}
	if e.QueueClass != nil {
		out.Class = *e.QueueClass
	}
	out.Reason = e.QueueReason
	if e.QueuedAt.Valid {
		out.QueuedAt = e.QueuedAt.Time.UTC().Format(time.RFC3339)
	}
	if e.AdmittedAt.Valid {
		admitted := e.AdmittedAt.Time.UTC().Format(time.RFC3339)
		out.AdmittedAt = &admitted
	}
	switch {
	case e.QueueWaitMs != nil:
		out.WaitMs = *e.QueueWaitMs
	case e.QueuedAt.Valid:
		out.WaitMs = time.Since(e.QueuedAt.Time).Milliseconds()
		if out.WaitMs < 0 {
			out.WaitMs = 0
		}
	}
	if e.Status == "queued" {
		out.Position = h.queuePosition(ctx, e)
	}
	return out
}

// queuePosition asks the engine's admission workflow where the run sits. A
// missing workflow (or a run no longer queued) is position 0.
func (h *Handler) queuePosition(ctx context.Context, e QuerierQueryExecution) int {
	if h.temporal == nil || !e.EngineID.Valid || e.QueueClass == nil {
		return 0
	}
	value, err := h.temporal.QueryWorkflow(ctx, workflows.AdmissionWorkflowID(uuidString(e.EngineID)), "", workflows.AdmissionStateQuery)
	if err != nil {
		return 0
	}
	var state workflows.AdmissionState
	if err := value.Get(&state); err != nil {
		return 0
	}
	position := 0
	for _, q := range state.Queued {
		if string(q.Class) != *e.QueueClass {
			continue
		}
		if q.ExecutionID == uuidString(e.ID) {
			return position + 1
		}
		position++
	}
	return 0
}

func executionSnapshot(e QuerierQueryExecution) ExecutionSnapshot {
	out := ExecutionSnapshot{
		ID:           uuidString(e.ID),
		WorkspaceID:  uuidString(e.WorkspaceID),
		Status:       e.Status,
		Sql:          e.Sql,
		CreatedAt:    timeString(e.StartedAt),
		RowsReturned: e.RowsReturned,
		DurationMs:   e.DurationMs,
		ErrorCode:    e.ErrorCode,
	}
	if len(e.TargetSnapshot) > 0 {
		out.Target = json.RawMessage(e.TargetSnapshot)
		var target struct {
			ReadOnly bool `json:"read_only"`
		}
		if err := json.Unmarshal(e.TargetSnapshot, &target); err == nil {
			out.ReadOnly = target.ReadOnly
		}
	}
	return out
}

func statementSnapshots(statements []QuerierQueryStatement) []StatementSnapshot {
	out := make([]StatementSnapshot, 0, len(statements))
	for _, stmt := range statements {
		out = append(out, statementSnapshot(stmt))
	}
	return out
}

func statementSnapshot(s QuerierQueryStatement) StatementSnapshot {
	out := StatementSnapshot{
		ID:           uuidString(s.ID),
		ExecutionID:  uuidString(s.ExecutionID),
		Position:     s.Position,
		Sql:          s.Sql,
		Status:       s.Status,
		ErrorCode:    s.ErrorCode,
		ErrorMessage: s.ErrorMessage,
		RowsReturned: s.RowsReturned,
		Truncated:    s.Truncated,
		DurationMs:   s.DurationMs,
		UpdateCount:  s.UpdateCount,
		ErrorLine:    s.ErrorLine,
		ErrorColumn:  s.ErrorColumn,
	}
	if len(s.ResultSets) > 0 {
		var sets []json.RawMessage
		if err := json.Unmarshal(s.ResultSets, &sets); err == nil {
			out.ResultCount = len(sets)
		}
	}
	if s.StartedAt.Valid {
		started := s.StartedAt.Time.UTC().Format(time.RFC3339)
		out.StartedAt = &started
	}
	if s.FinishedAt.Valid {
		finished := s.FinishedAt.Time.UTC().Format(time.RFC3339)
		out.FinishedAt = &finished
	}
	return out
}

func sendExecutionStatus(logger *slog.Logger, conn *websocket.Conn, executionID string, seq *int64, status string, code *string) {
	sendEvent(logger, conn, WSEvent{
		Type:        "execution_status",
		ExecutionID: executionID,
		Seq:         nextSeq(seq),
		TS:          now(),
		Status:      status,
		ErrorCode:   code,
	})
}

func sendEvent(logger *slog.Logger, conn *websocket.Conn, event WSEvent) {
	var lastErr error
	for i := 0; i < maxWriteRetry; i++ {
		conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		if err := conn.WriteJSON(event); err != nil {
			lastErr = err
			time.Sleep(time.Duration(100*(i+1)) * time.Millisecond)
			continue
		}
		return
	}
	logger.Error("websocket write failed after retries", "err", lastErr)
}

func terminal(status string) bool {
	return status == "finished" || status == "failed" || status == "cancelled"
}

func nextSeq(seq *int64) int64 {
	*seq = *seq + 1
	return *seq
}

func now() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func timeString(ts db.Timestamptz) string {
	if ts.Valid {
		return ts.Time.UTC().Format(time.RFC3339)
	}
	return now()
}

func uuidString(id db.UUID) string {
	return uuid.UUID(id.Bytes).String()
}

func strPtr(s string) *string { return &s }

func intPtr(i int) *int { return &i }
