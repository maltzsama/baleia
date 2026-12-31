package repo

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"gorm.io/gorm"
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

// MarkFavorite marks an item and returns when it was first marked; marking one that
// is marked already changes nothing. It reports ErrFavoritesFull rather than pass
// MaxFavorites. The person's row is locked for the count and the insert, so two
// adds at once cannot both pass the check.
func (r *Repo) MarkFavorite(ctx context.Context, user, workspace db.UUID, kind string, resource db.UUID, now time.Time) (time.Time, error) {
	var markedAt time.Time
	err := r.Users.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row := model.Favorite{
			UserID: model.UUID(UUIDString(user)), WorkspaceID: model.UUID(UUIDString(workspace)),
			Kind: model.Text(kind), ResourceID: model.UUID(UUIDString(resource)), CreatedAt: now.UTC().Truncate(time.Microsecond),
		}
		if _, err := lockUser(tx, string(row.UserID)); err != nil {
			return err
		}
		var existing []model.Favorite
		if err := tx.Where("user_id = ? AND workspace_id = ? AND kind = ? AND resource_id = ?",
			row.UserID, row.WorkspaceID, row.Kind, row.ResourceID).Limit(1).Find(&existing).Error; err != nil {
			return err
		}
		if len(existing) > 0 {
			markedAt = existing[0].CreatedAt
			return nil
		}
		var held int64
		if err := tx.Model(&model.Favorite{}).
			Where("user_id = ? AND workspace_id = ?", row.UserID, row.WorkspaceID).
			Count(&held).Error; err != nil {
			return err
		}
		if held >= MaxFavorites {
			return ErrFavoritesFull
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		// Answer with the time the database actually stored: MySQL and
		// MariaDB keep milliseconds on created_at, so the value read back can
		// differ from row.CreatedAt below the millisecond (#1609).
		var stored model.Favorite
		if err := tx.Select("created_at").Where("user_id = ? AND workspace_id = ? AND kind = ? AND resource_id = ?",
			row.UserID, row.WorkspaceID, row.Kind, row.ResourceID).Take(&stored).Error; err != nil {
			return err
		}
		markedAt = stored.CreatedAt
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	return markedAt, err
}

// UnmarkFavorite unmarks an item; one that was not marked is not an error.
func (r *Repo) UnmarkFavorite(ctx context.Context, user, workspace db.UUID, kind string, resource db.UUID) error {
	return r.Users.db.WithContext(ctx).
		Where("user_id = ? AND workspace_id = ? AND kind = ? AND resource_id = ?",
			UUIDString(user), UUIDString(workspace), kind, UUIDString(resource)).
		Delete(&model.Favorite{}).Error
}
