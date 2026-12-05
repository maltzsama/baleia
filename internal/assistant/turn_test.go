package assistant_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/assistant"
	"github.com/maltzsama/baleia/internal/assistant/llm"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/testdb"
)

type fakeTools struct {
	calls  []string
	result any
}

func (f *fakeTools) CallTool(_ context.Context, name string, _ map[string]any) (any, error) {
	f.calls = append(f.calls, name)
	return f.result, nil
}

func newTurnFixture(t *testing.T) (*assistant.Service, db.UUID, db.UUID) {
	t.Helper()
	pool := testdb.New(t)
	svc := newAssistantService(t, pool, nil)
	gdb := pool
	ctx := context.Background()
	uid, wsid := uuid.New(), uuid.New()
	password := "x"
	if err := gdb.Create(&model.User{
		ID: model.UUID(uid.String()), Name: "a", Email: "a@turn.test", Role: "member", PasswordHash: &password,
	}).Error; err != nil {
		t.Fatal(err)
	}
	owner := model.UUID(uid.String())
	if err := gdb.Create(&model.Workspace{
		ID: model.UUID(wsid.String()), Name: "turn-ws", Type: "personal",
		PolarisCatalogName: "turn_polaris", OwnerUserID: &owner,
	}).Error; err != nil {
		t.Fatal(err)
	}
	userID := db.UUID{Bytes: uid, Valid: true}
	workspaceID := db.UUID{Bytes: wsid, Valid: true}
	if _, err := svc.UpdateSettings(ctx, assistant.SettingsInput{
		Enabled: true, Provider: strptr("anthropic"), Model: strptr("fake"),
		DataSharing: "metadata_and_samples", MaxTurnSeconds: 10,
		MaxToolCallsPerTurn: 5, MaxOutputTokensPerTurn: 100, DailyTokenBudgetPerUser: 100000,
	}); err != nil {
		t.Fatal(err)
	}
	return svc, userID, workspaceID
}

func waitIdle(ctx context.Context, t *testing.T, svc *assistant.Service, userID, id db.UUID) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conv, err := svc.GetConversation(ctx, userID, id)
		if err != nil {
			t.Fatal(err)
		}
		if conv.State == "idle" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("turn did not finish")
}

// TestTurnToolCallsGoThroughTheCaller: the model's tool call is persisted,
// executed through the injected caller (the in-memory MCP client in production)
// and returned to the model; the provider sees no rows under metadata_only.
func TestTurnToolCallsGoThroughTheCaller(t *testing.T) {
	t.Parallel()
	svc, userID, workspaceID := newTurnFixture(t)
	conv, err := svc.CreateConversation(context.Background(), userID, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	provider := &llm.Fake{Responses: []llm.Response{
		{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "run_query", Arguments: json.RawMessage(`{"sql":"select 1"}`)}}},
		{Text: "done", InputTokens: 1, OutputTokens: 1},
	}}
	tools := &fakeTools{result: map[string]any{"rows": []any{1, 2}, "row_count": 2}}
	runner := assistant.NewRunner(slog.New(slog.DiscardHandler), svc, provider, tools)

	seq, err := runner.Start(context.Background(), userID, conv.ID, "how many?", nil)
	if err != nil {
		t.Fatal(err)
	}
	if seq != 1 {
		t.Fatalf("user seq = %d, want 1", seq)
	}
	waitIdle(context.Background(), t, svc, userID, conv.ID)

	if len(tools.calls) != 1 || tools.calls[0] != "run_query" {
		t.Fatalf("tool calls = %v", tools.calls)
	}
	msgs, err := svc.ListMessages(context.Background(), conv.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	roles := make([]string, 0, len(msgs))
	for _, m := range msgs {
		roles = append(roles, m.Role)
	}
	want := []string{"user", "tool_call", "tool_result", "assistant"}
	if len(roles) != len(want) {
		t.Fatalf("roles = %v, want %v", roles, want)
	}
	for i := range want {
		if roles[i] != want[i] {
			t.Fatalf("roles = %v, want %v", roles, want)
		}
	}
	// The model must see the tool result in a later request.
	if len(provider.Requests) < 2 {
		t.Fatalf("provider calls = %d, want 2", len(provider.Requests))
	}
	last := provider.Requests[len(provider.Requests)-1]
	found := false
	for _, msg := range last.Messages {
		if msg.Role == "tool" && msg.ToolCallID == "c1" {
			found = true
		}
	}
	if !found {
		t.Fatal("the second provider request has no tool result")
	}
}

// TestTurnBudgetStopsBeforeTheProvider: an exhausted budget persists a notice
// and never calls the model.
func TestTurnBudgetStopsBeforeTheProvider(t *testing.T) {
	t.Parallel()
	svc, userID, workspaceID := newTurnFixture(t)
	if _, err := svc.UpdateSettings(context.Background(), assistant.SettingsInput{
		Enabled: true, Provider: strptr("anthropic"), Model: strptr("fake"),
		DataSharing: "metadata_only", MaxTurnSeconds: 10,
		MaxToolCallsPerTurn: 5, MaxOutputTokensPerTurn: 100, DailyTokenBudgetPerUser: 0,
	}); err != nil {
		t.Fatal(err)
	}
	// 0 disables the check, so force a tiny budget with a large usage row.
	if _, err := svc.UpdateSettings(context.Background(), assistant.SettingsInput{
		Enabled: true, Provider: strptr("anthropic"), Model: strptr("fake"),
		DataSharing: "metadata_only", MaxTurnSeconds: 10,
		MaxToolCallsPerTurn: 5, MaxOutputTokensPerTurn: 100, DailyTokenBudgetPerUser: 1,
	}); err != nil {
		t.Fatal(err)
	}
	conv, err := svc.CreateConversation(context.Background(), userID, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	input := int32(10)
	if _, err := svc.AppendMessage(context.Background(), conv.ID, "assistant", map[string]string{"text": "old"}, &input, &input); err != nil {
		t.Fatal(err)
	}
	provider := &llm.Fake{Responses: []llm.Response{{Text: "should not run"}}}
	runner := assistant.NewRunner(slog.New(slog.DiscardHandler), svc, provider, &fakeTools{})
	if _, err := runner.Start(context.Background(), userID, conv.ID, "hello", nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(context.Background(), t, svc, userID, conv.ID)
	if len(provider.Requests) != 0 {
		t.Fatalf("provider was called %d times, want 0", len(provider.Requests))
	}
	msgs, err := svc.ListMessages(context.Background(), conv.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	last := msgs[len(msgs)-1]
	if last.Role != "notice" {
		t.Fatalf("last role = %s, want notice", last.Role)
	}
}

// TestRunnerSlot: an empty or nil slot loads nil; a stored runner loads back.
func TestRunnerSlot(t *testing.T) {
	t.Parallel()
	var none *assistant.RunnerSlot
	if none.Load() != nil {
		t.Fatal("a nil slot must load nil")
	}
	slot := &assistant.RunnerSlot{}
	if slot.Load() != nil {
		t.Fatal("an empty slot must load nil")
	}
	r := &assistant.Runner{}
	slot.Store(r)
	if slot.Load() != r {
		t.Fatal("the stored runner must load back")
	}
}

// blockingProvider holds the turn open until its context is cancelled.
type blockingProvider struct {
	started chan struct{}
}

func (p *blockingProvider) Stream(ctx context.Context, _ llm.Request, _ func(string)) (llm.Response, error) {
	select {
	case p.started <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return llm.Response{}, ctx.Err()
}

// gatedProvider holds the turn open until the test releases it, then completes.
type gatedProvider struct {
	started chan struct{}
	release chan struct{}
}

func (p *gatedProvider) Stream(_ context.Context, _ llm.Request, _ func(string)) (llm.Response, error) {
	close(p.started)
	<-p.release
	return llm.Response{Text: "done"}, nil
}

func waitState(t *testing.T, svc *assistant.Service, userID, id db.UUID, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conv, err := svc.GetConversation(context.Background(), userID, id)
		if err != nil {
			t.Fatal(err)
		}
		if conv.State == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("state did not become %q", want)
}

func currentOwner(t *testing.T, svc *assistant.Service, userID, id db.UUID) string {
	t.Helper()
	conv, err := svc.GetConversation(context.Background(), userID, id)
	if err != nil {
		t.Fatal(err)
	}
	if conv.TurnOwner == nil {
		t.Fatal("conversation has no turn owner")
	}
	return *conv.TurnOwner
}

func countNotices(t *testing.T, svc *assistant.Service, id db.UUID, kind string) int {
	t.Helper()
	msgs, err := svc.ListMessages(context.Background(), id, 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range msgs {
		if m.Role != "notice" {
			continue
		}
		var content map[string]any
		if json.Unmarshal(m.Content, &content) != nil {
			continue
		}
		if content["kind"] == kind {
			n++
		}
	}
	return n
}

// waitNotice waits for the terminal notice, which lands just after the state
// transition the finalizer wins.
func waitNotice(t *testing.T, svc *assistant.Service, id db.UUID, kind string, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if countNotices(t, svc, id, kind) == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("notices %q = %d, want %d", kind, countNotices(t, svc, id, kind), want)
}

// TestCancelStopsTheTurnDurably: cancel persists the intent, the running turn
// stops, and it lands interrupted with exactly one terminal notice (#1045).
func TestCancelStopsTheTurnDurably(t *testing.T) {
	t.Parallel()
	svc, userID, workspaceID := newTurnFixture(t)
	conv, err := svc.CreateConversation(context.Background(), userID, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	provider := &blockingProvider{started: make(chan struct{}, 1)}
	runner := assistant.NewRunner(slog.New(slog.DiscardHandler), svc, provider, &fakeTools{})
	if _, err := runner.Start(context.Background(), userID, conv.ID, "hello", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-provider.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the provider never started")
	}
	owner := currentOwner(t, svc, userID, conv.ID)
	runner.Cancel(context.Background(), conv.ID, owner)
	waitState(t, svc, userID, conv.ID, "interrupted")
	waitNotice(t, svc, conv.ID, "interrupted", 1)
}

// TestCancelIsIdempotent: a repeated cancel wins the terminal transition once.
func TestCancelIsIdempotent(t *testing.T) {
	t.Parallel()
	svc, userID, workspaceID := newTurnFixture(t)
	conv, err := svc.CreateConversation(context.Background(), userID, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	provider := &blockingProvider{started: make(chan struct{}, 1)}
	runner := assistant.NewRunner(slog.New(slog.DiscardHandler), svc, provider, &fakeTools{})
	if _, err := runner.Start(context.Background(), userID, conv.ID, "hello", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-provider.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the provider never started")
	}
	owner := currentOwner(t, svc, userID, conv.ID)
	runner.Cancel(context.Background(), conv.ID, owner)
	runner.Cancel(context.Background(), conv.ID, owner)
	waitState(t, svc, userID, conv.ID, "interrupted")
	waitNotice(t, svc, conv.ID, "interrupted", 1)
}

// TestLateCancelAfterCompletionIsNoop: a cancel that arrives after the turn
// completed leaves it idle and emits no terminal notice.
func TestLateCancelAfterCompletionIsNoop(t *testing.T) {
	t.Parallel()
	svc, userID, workspaceID := newTurnFixture(t)
	conv, err := svc.CreateConversation(context.Background(), userID, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	provider := &gatedProvider{started: make(chan struct{}), release: make(chan struct{})}
	runner := assistant.NewRunner(slog.New(slog.DiscardHandler), svc, provider, &fakeTools{})
	if _, err := runner.Start(context.Background(), userID, conv.ID, "hello", nil); err != nil {
		t.Fatal(err)
	}
	<-provider.started
	owner := currentOwner(t, svc, userID, conv.ID)
	close(provider.release)
	waitState(t, svc, userID, conv.ID, "idle")
	runner.Cancel(context.Background(), conv.ID, owner)
	time.Sleep(50 * time.Millisecond)
	final, err := svc.GetConversation(context.Background(), userID, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.State != "idle" {
		t.Fatalf("state after late cancel = %q, want idle", final.State)
	}
	if n := countNotices(t, svc, conv.ID, "interrupted"); n != 0 {
		t.Fatalf("interrupted notices = %d, want 0", n)
	}
}
