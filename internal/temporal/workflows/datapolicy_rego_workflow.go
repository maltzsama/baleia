package workflows

import (
	"time"

	"github.com/maltzsama/baleia/internal/temporal/activities"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// DataPolicyRegoInput names the catalog's Rego draft version to validate.
type DataPolicyRegoInput struct {
	CatalogID string `json:"catalog_id"`
	Version   int64  `json:"version"`
}

// DataPolicyRegoWorkflow checks a catalog's hosted Rego (ADR 0034) in the
// worker: the OPA validator service does the check, test and eval, and the
// activity records the outcome on the draft. The API waits for it.
func DataPolicyRegoWorkflow(ctx workflow.Context, in DataPolicyRegoInput) error {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 2 * time.Minute,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 2},
	})
	return workflow.ExecuteActivity(ctx, activities.ValidateDataPolicyRego, activities.ValidateDataPolicyRegoParams{
		CatalogID: in.CatalogID, Version: in.Version,
	}).Get(ctx, nil)
}
