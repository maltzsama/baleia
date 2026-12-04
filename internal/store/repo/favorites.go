package repo

import (
	"context"
	"errors"
	"time"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrFavoritesFull is returned when a person already holds the most favorites a
// workspace allows.
var ErrFavoritesFull = errors.New("favorites: limit reached")

// MaxFavorites bounds one person's favorites in one workspace.
const MaxFavorites = 100

// Favorite is one marked item as stored: what it is, not whether it can still be seen.
type Favorite struct {
	Kind       string
	ResourceID db.UUID
	CreatedAt  time.Time
}

// FavoritesOf returns the person's favorites in a workspace, newest first.
func (r *Repo) FavoritesOf(ctx context.Context, user, workspace db.UUID) ([]Favorite, error) {
	var rows []model.Favorite
	err := r.Users.db.WithContext(ctx).
		Where("user_id = ? AND workspace_id = ?", UUIDString(user), UUIDString(workspace)).
		Order("created_at DESC").Order("resource_id").
		Limit(MaxFavorites).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]Favorite, len(rows))
	for i, row := range rows {
		out[i] = Favorite{Kind: string(row.Kind), ResourceID: PGUUID(string(row.ResourceID)), CreatedAt: row.CreatedAt}
	}
	return out, nil
}

// MarkFavorite marks an item; marking one that is marked already changes nothing.
// It reports ErrFavoritesFull rather than pass MaxFavorites.
func (r *Repo) MarkFavorite(ctx context.Context, user, workspace db.UUID, kind string, resource db.UUID, now time.Time) error {
	return r.Users.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row := model.Favorite{
			UserID: model.UUID(UUIDString(user)), WorkspaceID: model.UUID(UUIDString(workspace)),
			Kind: model.Text(kind), ResourceID: model.UUID(UUIDString(resource)), CreatedAt: now.UTC(),
		}
		var held int64
		if err := tx.Model(&model.Favorite{}).
			Where("user_id = ? AND workspace_id = ?", row.UserID, row.WorkspaceID).
			Count(&held).Error; err != nil {
			return err
		}
		var already int64
		if err := tx.Model(&model.Favorite{}).
			Where("user_id = ? AND workspace_id = ? AND kind = ? AND resource_id = ?", row.UserID, row.WorkspaceID, row.Kind, row.ResourceID).
			Count(&already).Error; err != nil {
			return err
		}
		if already == 0 && held >= MaxFavorites {
			return ErrFavoritesFull
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
	})
}

// UnmarkFavorite unmarks an item; one that was not marked is not an error.
func (r *Repo) UnmarkFavorite(ctx context.Context, user, workspace db.UUID, kind string, resource db.UUID) error {
	return r.Users.db.WithContext(ctx).
		Where("user_id = ? AND workspace_id = ? AND kind = ? AND resource_id = ?",
			UUIDString(user), UUIDString(workspace), kind, UUIDString(resource)).
		Delete(&model.Favorite{}).Error
}
