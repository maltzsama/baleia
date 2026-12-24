package trino

import (
	"context"
	"errors"
	"testing"
)

// TestClient_NotConfigured: every request of a client without a coordinator
// fails with ErrNotConfigured, not on a URL with no scheme (#1425).
func TestClient_NotConfigured(t *testing.T) {
	t.Parallel()
	c := New("", "baleia")
	const id = "20240101_120000_00001_abcde"
	for name, call := range map[string]func(context.Context) error{
		"info":    func(ctx context.Context) error { _, err := c.Info(ctx); return err },
		"execute": func(ctx context.Context) error { _, err := c.Execute(ctx, "SELECT 1", "", ""); return err },
		"list":    func(ctx context.Context) error { _, err := c.ListQueries(ctx); return err },
		"get":     func(ctx context.Context) error { _, err := c.GetQuery(ctx, id); return err },
		"stages":  func(ctx context.Context) error { _, err := c.GetQueryStages(ctx, id); return err },
		"kill":    func(ctx context.Context) error { return c.KillQuery(ctx, id, "") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if err := call(t.Context()); !errors.Is(err, ErrNotConfigured) {
				t.Fatalf("error = %v, want ErrNotConfigured", err)
			}
		})
	}
}
