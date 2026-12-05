package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/testdb"
)

func apiKeyFixture(t *testing.T, expires *time.Time) (db.Querier, string, db.User, db.ApiKey) {
	t.Helper()
	pool := testdb.New(t)
	q := repo.New(pool)
	ctx := context.Background()
	password := "not-used-by-api-keys"
	user, err := q.CreateUser(ctx, db.CreateUserParams{
		Name:         "API Key User",
		Email:        "api-key@example.test",
		PasswordHash: &password,
		Role:         "member",
		AuthProvider: "local",
	})
	if err != nil {
		t.Fatal(err)
	}
	const secret = "bal_test_secret"
	var expiresAt db.Timestamptz
	if expires != nil {
		expiresAt = db.Timestamptz{Time: *expires, Valid: true}
	}
	key, err := q.CreateAPIKey(ctx, db.CreateAPIKeyParams{
		UserID:    user.ID,
		Name:      "test key",
		KeyHash:   auth.HashAPIKey(secret),
		Prefix:    secret[:8],
		Scopes:    []string{"*"},
		ExpiresAt: expiresAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	return q, secret, user, key
}

func runAuth(t *testing.T, q db.Querier, method, path, operation, apiKey string) (*httptest.ResponseRecorder, context.Context, bool) {
	t.Helper()
	var got context.Context
	called := false
	handler := func(ctx context.Context, w http.ResponseWriter, _ *http.Request, _ any) (any, error) {
		called = true
		got = ctx
		w.WriteHeader(http.StatusOK)
		return nil, nil
	}
	req := httptest.NewRequest(method, path, nil)
	if apiKey != "" {
		req.Header.Set("X-Api-Key", apiKey)
	}
	rec := httptest.NewRecorder()
	if _, err := authMiddlewareFunc("test-secret", q, nil)(handler, operation)(context.Background(), rec, req, nil); err != nil {
		t.Fatal(err)
	}
	return rec, got, called
}

func TestAPIKey_Authenticates(t *testing.T) {
	t.Parallel()
	q, secret, user, key := apiKeyFixture(t, nil)

	rec, ctx, called := runAuth(t, q, http.MethodGet, "/api/v1/workspaces", "ListWorkspaces", secret)
	if rec.Code != http.StatusOK || !called {
		t.Fatalf("status=%d called=%v, want 200", rec.Code, called)
	}
	if got := auth.UserIDFromContext(ctx); got != user.ID.String() {
		t.Errorf("user = %q, want %q", got, user.ID.String())
	}
	if got := auth.RoleFromContext(ctx); got != "member" {
		t.Errorf("role = %q, want member", got)
	}
	if _, _, method := audit.ActorOf(ctx); method != audit.AuthAPIKey {
		t.Errorf("audit method = %q, want %q", method, audit.AuthAPIKey)
	}

	// last_used_at is touched on a successful authentication.
	updated, err := q.GetAPIKeyByID(context.Background(), db.GetAPIKeyByIDParams{ID: key.ID, UserID: user.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !updated.LastUsedAt.Valid {
		t.Error("last_used_at was not updated")
	}

	if err := q.DeleteAPIKey(context.Background(), db.DeleteAPIKeyParams{ID: key.ID, UserID: user.ID}); err != nil {
		t.Fatal(err)
	}
	rec, _, called = runAuth(t, q, http.MethodGet, "/api/v1/workspaces", "ListWorkspaces", secret)
	if rec.Code != http.StatusUnauthorized || called {
		t.Fatalf("revoked key: status=%d called=%v, want 401", rec.Code, called)
	}
}

// keyLastUsed reads the key's recorded last use back.
func keyLastUsed(t *testing.T, q db.Querier, user db.User, key db.ApiKey) db.Timestamptz {
	t.Helper()
	got, err := q.GetAPIKeyByID(context.Background(), db.GetAPIKeyByIDParams{ID: key.ID, UserID: user.ID})
	if err != nil {
		t.Fatal(err)
	}
	return got.LastUsedAt
}

// TestAPIKey_LastUseIsApproximate: a request inside the write interval does
// not write again, so a busy key does not write its row on every request, and
// the recorded time stays where the first use put it (#1275).
func TestAPIKey_LastUseIsApproximate(t *testing.T) {
	t.Parallel()
	q, secret, user, key := apiKeyFixture(t, nil)
	if keyLastUsed(t, q, user, key).Valid {
		t.Fatal("a new key has a last use")
	}

	if rec, _, called := runAuth(t, q, http.MethodGet, "/api/v1/workspaces", "ListWorkspaces", secret); rec.Code != http.StatusOK || !called {
		t.Fatalf("first request: status=%d called=%v", rec.Code, called)
	}
	first := keyLastUsed(t, q, user, key)
	if !first.Valid {
		t.Fatal("the first use was not recorded")
	}
	for range 3 {
		if rec, _, called := runAuth(t, q, http.MethodGet, "/api/v1/workspaces", "ListWorkspaces", secret); rec.Code != http.StatusOK || !called {
			t.Fatalf("later request: status=%d called=%v", rec.Code, called)
		}
	}
	if again := keyLastUsed(t, q, user, key); !again.Time.Equal(first.Time) {
		t.Errorf("last use moved from %s to %s inside the interval", first.Time, again.Time)
	}
}

func TestAPIKey_CannotMintKeys(t *testing.T) {
	t.Parallel()
	q, secret, _, _ := apiKeyFixture(t, nil)

	for _, tc := range []struct{ method, path, operation string }{
		{http.MethodPost, "/api/v1/api-keys", "CreateApiKey"},
		{http.MethodGet, "/api/v1/api-keys", "ListApiKeys"},
		{http.MethodGet, "/api/v1/auth/me", "GetMe"},
		{http.MethodPatch, "/api/v1/me/password", "UpdatePassword"},
	} {
		rec, _, called := runAuth(t, q, tc.method, tc.path, tc.operation, secret)
		if rec.Code != http.StatusForbidden || called {
			t.Errorf("%s %s: status=%d called=%v, want 403", tc.method, tc.path, rec.Code, called)
		}
	}
}

func TestAPIKey_Expired(t *testing.T) {
	t.Parallel()
	past := time.Now().Add(-time.Minute)
	q, secret, user, key := apiKeyFixture(t, &past)

	rec, _, called := runAuth(t, q, http.MethodGet, "/api/v1/workspaces", "ListWorkspaces", secret)
	if rec.Code != http.StatusUnauthorized || called {
		t.Fatalf("status=%d called=%v, want 401", rec.Code, called)
	}
	// A failed attempt is not a use.
	if keyLastUsed(t, q, user, key).Valid {
		t.Error("an expired key recorded a use")
	}
}

func TestAPIKey_Invalid(t *testing.T) {
	t.Parallel()
	q, _, user, key := apiKeyFixture(t, nil)

	rec, _, called := runAuth(t, q, http.MethodGet, "/api/v1/workspaces", "ListWorkspaces", "bal_wrong")
	if rec.Code != http.StatusUnauthorized || called {
		t.Fatalf("status=%d called=%v, want 401", rec.Code, called)
	}
	if keyLastUsed(t, q, user, key).Valid {
		t.Error("a wrong secret recorded a use of another key")
	}
}

// TestSuspendedCannotUseAPIKey: the middleware applies the status gate, so a
// suspended account cannot authenticate with a surviving key (#283).
func TestSuspendedCannotUseAPIKey(t *testing.T) {
	t.Parallel()
	q, secret, user, key := apiKeyFixture(t, nil)
	reason := "admin"
	if _, err := q.SuspendUser(context.Background(), db.SuspendUserParams{ID: user.ID, SuspendedReason: &reason}); err != nil {
		t.Fatal(err)
	}

	rec, _, called := runAuth(t, q, http.MethodGet, "/api/v1/workspaces", "ListWorkspaces", secret)
	if rec.Code != http.StatusUnauthorized || called {
		t.Fatalf("status=%d called=%v, want 401", rec.Code, called)
	}
	if keyLastUsed(t, q, user, key).Valid {
		t.Error("a suspended owner's key recorded a use")
	}
}

// biKeyQuerier returns a BI key for any hash: the API must reject it before
// looking at scopes or the owner (ADR 0017).
type biKeyQuerier struct{ db.Querier }

func (biKeyQuerier) GetAPIKeyByHash(context.Context, string) (db.ApiKey, error) {
	return db.ApiKey{Kind: "bi", Scopes: []string{"bi"}}, nil
}

// TestAPIKey_BIKeyRejected: a workspace-bound BI key authenticates only at the
// BI gateway, never on the API.
func TestAPIKey_BIKeyRejected(t *testing.T) {
	t.Parallel()
	rec, _, called := runAuth(t, biKeyQuerier{}, http.MethodGet, "/api/v1/workspaces", "ListWorkspaces", "bal_bi")
	if rec.Code != http.StatusUnauthorized || called {
		t.Fatalf("status=%d called=%v, want 401", rec.Code, called)
	}
}
