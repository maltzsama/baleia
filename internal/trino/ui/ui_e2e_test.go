//go:build e2e

package ui_test

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/trino"
	"github.com/maltzsama/baleia/internal/trino/ui"
)

// TestCoordinator_UIAPIShapes pins the login and the /ui/api/* shapes the
// adapter reads against a real coordinator (Trino 484), so an upgrade that
// changes them fails here and not in the monitoring page (#1336). It runs with
// the E2E_TRINO_* variables of make e2e and is skipped without them.
func TestCoordinator_UIAPIShapes(t *testing.T) {
	url, user, password := os.Getenv("E2E_TRINO_URL"), os.Getenv("E2E_TRINO_ADMIN_USER"), os.Getenv("E2E_TRINO_PASSWORD")
	if url == "" || user == "" {
		t.Skip("E2E_TRINO_URL and E2E_TRINO_ADMIN_USER are not set")
	}
	hc := &http.Client{Transport: &http.Transport{}, Timeout: time.Minute}
	if file := os.Getenv("E2E_TRINO_CA_FILE"); file != "" {
		pem, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if hc, err = trino.WithRootCAs(hc, string(pem)); err != nil {
			t.Fatal(err)
		}
	}
	c := ui.New(url, user, password, hc)
	ctx := context.Background()

	stats, err := c.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.TotalAvailableProcessors <= 0 {
		t.Errorf("stats = %+v, want processors", stats)
	}
	workers, err := c.Workers(ctx)
	if err != nil {
		t.Fatalf("Workers: %v", err)
	}
	if len(workers) == 0 {
		t.Fatal("no nodes")
	}
	var reported int
	for _, w := range workers {
		if w.Status != nil {
			reported++
			if w.Status.Processors <= 0 || w.Status.Pool.MaxBytes <= 0 {
				t.Errorf("node %s status = %+v", w.NodeID, w.Status)
			}
		}
	}
	if reported == 0 {
		t.Error("no node reported its status")
	}
}
