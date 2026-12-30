package activities

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/dialect"
	"github.com/maltzsama/baleia/internal/workbench/resultaccess"
)

// effectPolicies is one enforcing engine that reports the published revision,
// which filters a table for everyone.
type effectPolicies struct {
	resultaccess.Engines
	rev datapolicy.Revision
	err error
}

func newEffectPolicies(t *testing.T) effectPolicies {
	t.Helper()
	raw, err := json.Marshal(datapolicy.Content{Catalogs: map[string]datapolicy.CatalogContent{uuid.NewString(): {
		Names: []string{"lake"},
		Tables: map[string]map[string]*datapolicy.TablePolicies{"s": {"t": {RowPolicies: []datapolicy.RowPolicy{{
			Name: "p", Mode: datapolicy.ModePermissive, Using: "true", To: []datapolicy.Subject{{Everyone: true}},
		}}}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return effectPolicies{rev: datapolicy.Revision{ID: uuid.New(), Content: raw}}
}

func (p effectPolicies) PublishedRevision(context.Context) (datapolicy.Revision, error) {
	return p.rev, p.err
}

func (p effectPolicies) GetRevision(context.Context, uuid.UUID) (datapolicy.Revision, error) {
	return p.rev, p.err
}

func (p effectPolicies) EngineStatus(context.Context, uuid.UUID) (datapolicy.EngineStatus, error) {
	return datapolicy.EngineStatus{ActiveRevision: p.rev.ID.String()}, p.err
}

func (effectPolicies) GetEngineByID(context.Context, db.UUID) (db.Engine, error) {
	return db.Engine{DataPolicies: true, Class: "federated"}, nil
}

// TestExecuteScript_RecordsThePolicyEffect: each statement carries the effect
// on it from before it runs, and a failure to read the policies records
// nothing and does not fail the run.
func TestExecuteScript_RecordsThePolicyEffect(t *testing.T) {
	broken := newEffectPolicies(t)
	broken.err = errors.New("database down")
	for name, tc := range map[string]struct {
		policies effectPolicies
		recorded bool
	}{"recorded": {newEffectPolicies(t), true}, "unreadable": {broken, false}} {
		store := newStatementStore(2)
		a := &Activities{dialects: dialect.NewRegistry(), store: store, engines: &fakeEngine{Engine: testTrino}, results: &fakeS3{}, cfg: testActivitiesConfig()}
		a.SetResultPolicies(resultaccess.Policies{Enabled: true, Revisions: tc.policies, Engines: tc.policies})
		p := scriptParams("SELECT 1", "SELECT 2")
		p.Identity.UserID = "u_1"
		if _, err := runScript(t, a, p); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, pos := range []int32{1, 2} {
			row := store.row(pos)
			if row.status != "finished" || (row.effect != nil) != tc.recorded {
				t.Errorf("%s: statement %d is %s with effect %v", name, pos, row.status, row.effect)
			}
		}
	}
}
