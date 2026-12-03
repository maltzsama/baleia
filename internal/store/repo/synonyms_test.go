package repo

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/maltzsama/baleia/internal/store/model"
	"gorm.io/gorm"
)

func TestSearchSynonyms(t *testing.T) {
	t.Parallel()
	f := semanticFixture(t)
	r := NewSearchSynonyms(f.gdb)
	ctx := context.Background()
	entry := func(term string, synonyms ...string) model.SearchSynonym {
		return model.SearchSynonym{
			ID: model.UUID(NewUUID()), WorkspaceID: f.ws, Term: model.Text(term),
			Synonyms: model.StringArray(synonyms), CreatedBy: f.owner, CreatedAt: time.Now().UTC(),
		}
	}
	first, err := r.Create(ctx, entry("receita", "faturamento", "revenue"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Create(ctx, entry("churn", "cancelamento")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Create(ctx, entry("receita", "x1")); !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Fatalf("a second entry for a term: %v, want gorm.ErrDuplicatedKey", err)
	}

	rows, err := r.List(ctx, string(f.ws))
	if err != nil || len(rows) != 2 {
		t.Fatalf("List = %v, %v", rows, err)
	}
	if len(rows[0].Synonyms) == 0 {
		t.Errorf("synonyms were not stored: %+v", rows[0])
	}
	if other, err := r.List(ctx, string(NewUUID())); err != nil || len(other) != 0 {
		t.Fatalf("another workspace's glossary = %v, %v", other, err)
	}

	if removed, err := r.Delete(ctx, string(NewUUID()), string(first.ID)); err != nil || removed {
		t.Errorf("deleting through another workspace = %v, %v", removed, err)
	}
	if removed, err := r.Delete(ctx, string(f.ws), string(first.ID)); err != nil || !removed {
		t.Errorf("Delete = %v, %v", removed, err)
	}
	if removed, _ := r.Delete(ctx, string(f.ws), string(first.ID)); removed {
		t.Error("deleting twice removes nothing")
	}
}

func TestSearchSynonyms_Update(t *testing.T) {
	t.Parallel()
	f := semanticFixture(t)
	r := NewSearchSynonyms(f.gdb)
	ctx := context.Background()
	at := time.Now().UTC().Truncate(time.Millisecond)
	entry := func(term string, synonyms ...string) model.SearchSynonym {
		return model.SearchSynonym{
			ID: model.UUID(NewUUID()), WorkspaceID: f.ws, Term: model.Text(term),
			Synonyms: model.StringArray(synonyms), CreatedBy: f.owner, CreatedAt: at, UpdatedAt: at,
		}
	}
	first, err := r.Create(ctx, entry("receita", "faturamento"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.Create(ctx, entry("churn", "cancelamento"))
	if err != nil {
		t.Fatal(err)
	}
	later := at.Add(time.Minute)

	row, outcome, err := r.Update(ctx, string(f.ws), string(first.ID), "receita liquida", model.StringArray{"revenue"}, at, later)
	if err != nil || outcome != GlossaryUpdated {
		t.Fatalf("Update = %v, %v", outcome, err)
	}
	if row.Term != "receita liquida" || !row.UpdatedAt.Equal(later) || !row.CreatedAt.Equal(at) {
		t.Errorf("row = %+v", row)
	}

	// The same read again is stale now.
	stale, outcome, err := r.Update(ctx, string(f.ws), string(first.ID), "x1", model.StringArray{"y1"}, at, later.Add(time.Minute))
	if err != nil || outcome != GlossaryConflict {
		t.Fatalf("stale Update = %v, %v", outcome, err)
	}
	if stale.Term != "receita liquida" || !stale.UpdatedAt.Equal(later) {
		t.Errorf("a conflict must hand back the current entry, got %+v", stale)
	}

	if _, _, err := r.Update(ctx, string(f.ws), string(second.ID), "receita liquida", model.StringArray{"z1"}, at, later); !errors.Is(err, gorm.ErrDuplicatedKey) {
		t.Errorf("a term another entry has: %v, want gorm.ErrDuplicatedKey", err)
	}
	if _, outcome, err := r.Update(ctx, string(f.ws), string(NewUUID()), "x1", model.StringArray{"y1"}, at, later); err != nil || outcome != GlossaryMissing {
		t.Errorf("an unknown entry = %v, %v", outcome, err)
	}
	if _, outcome, err := r.Update(ctx, string(NewUUID()), string(second.ID), "x1", model.StringArray{"y1"}, at, later); err != nil || outcome != GlossaryMissing {
		t.Errorf("an entry of another workspace = %v, %v", outcome, err)
	}
}
