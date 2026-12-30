package repo

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/maltzsama/baleia/internal/store/model"
	"gorm.io/gorm"
)

// SearchSynonyms persists the search glossary of each workspace (#943).
type SearchSynonyms struct{ db *gorm.DB }

// NewSearchSynonyms builds the glossary store.
func NewSearchSynonyms(db *gorm.DB) *SearchSynonyms { return &SearchSynonyms{db: db} }

// List is a workspace's glossary entries, oldest first.
func (r *SearchSynonyms) List(ctx context.Context, workspaceID string) ([]model.SearchSynonym, error) {
	var rows []model.SearchSynonym
	err := r.db.WithContext(ctx).Where("workspace_id = ?", workspaceID).Order("created_at").Order("term").Find(&rows).Error
	return rows, err
}

// Create stores an entry. A workspace has one entry per term: another one
// fails with gorm.ErrDuplicatedKey.
func (r *SearchSynonyms) Create(ctx context.Context, row model.SearchSynonym) (model.SearchSynonym, error) {
	if err := r.db.WithContext(ctx).Create(&row).Error; err != nil {
		return model.SearchSynonym{}, err
	}
	return row, nil
}

// GlossaryOutcome says what an Update did.
type GlossaryOutcome int

// The outcomes of Update.
const (
	// GlossaryUpdated: the entry was changed.
	GlossaryUpdated GlossaryOutcome = iota
	// GlossaryMissing: the workspace has no such entry.
	GlossaryMissing
	// GlossaryConflict: the entry changed after the caller read it.
	GlossaryConflict
)

// Update replaces the term and synonyms of an entry of the workspace when it
// still has the update time the caller read, so an edit never overwrites a
// change it did not see. On a conflict the entry as it is now comes back. A
// term another entry already has fails with gorm.ErrDuplicatedKey.
func (r *SearchSynonyms) Update(ctx context.Context, workspaceID, id string, term model.Text, synonyms model.StringArray, expected, now time.Time) (model.SearchSynonym, GlossaryOutcome, error) {
	// The column keeps milliseconds: the value handed back is the value stored.
	now = now.UTC().Truncate(time.Millisecond)
	var (
		row     model.SearchSynonym
		outcome GlossaryOutcome
	)
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&model.SearchSynonym{}).
			Where("workspace_id = ? AND id = ? AND updated_at = ?", workspaceID, id, expected.UTC().Truncate(time.Millisecond)).
			Select("Term", "Synonyms", "UpdatedAt").
			Updates(&model.SearchSynonym{Term: term, Synonyms: synonyms, UpdatedAt: now})
		if res.Error != nil {
			return res.Error
		}
		found := tx.Where("workspace_id = ? AND id = ?", workspaceID, id).Take(&row)
		switch {
		case errors.Is(found.Error, gorm.ErrRecordNotFound):
			outcome = GlossaryMissing
			return nil
		case found.Error != nil:
			return found.Error
		case res.RowsAffected == 0:
			outcome = GlossaryConflict
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	return row, outcome, err
}

// Delete removes an entry of the workspace and reports whether it existed.
func (r *SearchSynonyms) Delete(ctx context.Context, workspaceID, id string) (bool, error) {
	res := r.db.WithContext(ctx).Where("workspace_id = ? AND id = ?", workspaceID, id).Delete(&model.SearchSynonym{})
	return res.RowsAffected > 0, res.Error
}
