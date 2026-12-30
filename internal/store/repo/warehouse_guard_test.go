package repo

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
)

// warehouseFixture is a followFixture that publishes policies.
type warehouseFixture struct {
	*followFixture
	published uuid.UUID
}

func newWarehouseFixture(t *testing.T) *warehouseFixture {
	t.Helper()
	return &warehouseFixture{followFixture: newFollowFixture(t)}
}

// at creates a connection of a kind at an address.
func (f *warehouseFixture) at(kind, url, config string) db.UUID {
	f.t.Helper()
	id := db.UUID{Bytes: uuid.New(), Valid: true}
	if _, err := f.r.CreateCatalogConnection(context.Background(), db.CreateCatalogConnectionParams{
		ID: id, Name: kind + " " + UUIDString(id), Type: kind, Url: url, Config: []byte(config),
	}); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// publish publishes a revision that holds policies for exactly the catalogs.
func (f *warehouseFixture) publish(reason datapolicy.RevisionReason, catalogs ...db.Catalog) error {
	f.t.Helper()
	content := datapolicy.Content{Catalogs: map[string]datapolicy.CatalogContent{}}
	for _, c := range catalogs {
		content.Catalogs[UUIDString(c.ID)] = datapolicy.CatalogContent{
			Tables: map[string]map[string]*datapolicy.TablePolicies{"sales": {"orders": {}}},
		}
	}
	raw, err := json.Marshal(content)
	if err != nil {
		f.t.Fatal(err)
	}
	rev, err := NewDataPolicies(f.gdb).PublishRevision(context.Background(),
		datapolicy.NewRevision(reason, raw, time.Now().Add(time.Hour), nil), f.published)
	if err == nil {
		f.published = rev.ID
	}
	return err
}

func (f *warehouseFixture) mustPublish(catalogs ...db.Catalog) {
	f.t.Helper()
	if err := f.publish(datapolicy.ReasonPublish, catalogs...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *warehouseFixture) allowed(step string, err error) {
	f.t.Helper()
	if err != nil {
		f.t.Errorf("%s = %v, want it allowed", step, err)
	}
}

// TestWarehouseGuard_FirstPublish: a catalog gets its first policy only while
// it is alone on its warehouse.
func TestWarehouseGuard_FirstPublish(t *testing.T) {
	t.Parallel()
	for _, reason := range []datapolicy.RevisionReason{datapolicy.ReasonPublish, datapolicy.ReasonRollback} {
		t.Run(string(reason), func(t *testing.T) {
			t.Parallel()
			f := newWarehouseFixture(t)
			a := f.catalog(f.source, "a", "wh")
			b := f.catalog(f.at("polaris", "http://polaris.test", `{}`), "b", "WH")
			wantRefused := func(step string) {
				t.Helper()
				var refused *datapolicy.RefusedError
				err := f.publish(reason, a)
				if !errors.As(err, &refused) || len(refused.Problems) != 1 ||
					refused.Problems[0].Code != datapolicy.ProblemWarehouseShared || refused.Problems[0].Detail != "b" {
					t.Errorf("%s = %v, want a refusal that names b", step, err)
				}
			}
			wantRefused("the first revision")
			f.mustPublish()
			wantRefused("a later revision")

			// Removing the other catalog, which disables it, settles the pair.
			f.enable(b, false)
			f.allowed("publish alone", f.publish(reason, a))
		})
	}
}
