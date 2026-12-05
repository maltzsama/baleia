package store_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/store"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/testdb"
)

// TestAPIKeyUsageUpgrade takes api_keys back to its shape before uses were
// told apart from never used (#1275), applies the migration twice and checks
// which keys are marked: only those from before uses were recorded that have
// no recorded use.
func TestAPIKeyUsageUpgrade(t *testing.T) {
	t.Parallel()
	db := testdb.New(t)

	hash := "x"
	owner := model.User{
		ID: model.UUID(uuid.NewString()), Name: "owner", Email: "owner-usage@example.test", PasswordHash: &hash,
		Role: "member", AuthProvider: "local", Status: "active", Kind: "human",
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err := db.Create(&owner).Error; err != nil {
		t.Fatalf("create owner: %v", err)
	}

	before := store.UsageTrackingBegan.Add(-24 * time.Hour)
	after := store.UsageTrackingBegan.Add(24 * time.Hour)
	used := before.Add(time.Hour)
	key := func(name string, created time.Time, lastUsed *time.Time) model.APIKey {
		return model.APIKey{
			ID: model.UUID(uuid.NewString()), UserID: owner.ID, Kind: "user", Name: name,
			KeyHash: model.Text("hash-" + name), Prefix: "bal_", Scopes: model.StringArray{"*"},
			CreatedAt: created, LastUsedAt: lastUsed,
		}
	}
	keys := map[string]model.APIKey{
		"old-never-seen": key("old-never-seen", before, nil),
		"old-used":       key("old-used", before, &used),
		"new-never-used": key("new-never-used", after, nil),
		"new-used":       key("new-used", after, &after),
	}

	if err := db.Migrator().DropColumn(&model.APIKey{}, "UsageUnknown"); err != nil {
		t.Fatalf("drop usage_unknown: %v", err)
	}
	for name := range keys {
		k := keys[name]
		if err := db.Omit("UsageUnknown").Create(&k).Error; err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}

	want := map[string]bool{"old-never-seen": true, "old-used": false, "new-never-used": false, "new-used": false}
	for run := 1; run <= 2; run++ {
		if err := store.MarkAPIKeysBeforeUsageTracking(db); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if !db.Migrator().HasColumn(&model.APIKey{}, "UsageUnknown") {
			t.Fatalf("run %d: api_keys.usage_unknown is missing", run)
		}
		for name, k := range keys {
			var got model.APIKey
			if err := db.First(&got, "id = ?", string(k.ID)).Error; err != nil {
				t.Fatalf("run %d: read %s: %v", run, name, err)
			}
			if got.UsageUnknown != want[name] {
				t.Errorf("run %d: %s usage_unknown = %v, want %v", run, name, got.UsageUnknown, want[name])
			}
		}
	}
}
