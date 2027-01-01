package opavalidator

import (
	"context"
	"testing"
	"time"

	"github.com/open-policy-agent/opa/v1/tester"
)

// TestReleaseRego runs the Baleia policy Rego suite (deploy/opa/baleia) with
// OPA's tester, the same engine `opa test` uses, so Go CI also catches a broken
// adapter or core rule. The Rego CI job runs `opa test` on it too.
func TestReleaseRego(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	results, err := tester.Run(ctx, "../../deploy/opa/baleia")
	if err != nil {
		t.Fatalf("run deploy/opa/baleia: %v", err)
	}
	for _, r := range results {
		if !r.Pass() {
			t.Errorf("Rego test %s.%s failed: %v", r.Package, r.Name, r.Error)
		}
	}
}
