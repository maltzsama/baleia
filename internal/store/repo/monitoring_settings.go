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

// GetMonitoringSetting returns the Lens poll intervals or db.ErrNoRows when
// nobody has saved them (treat that as the defaults).
func (r *Repo) GetMonitoringSetting(ctx context.Context) (model.MonitoringSetting, error) {
	var row model.MonitoringSetting
	err := r.Users.db.WithContext(ctx).Where("id = ?", true).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return model.MonitoringSetting{}, db.ErrNoRows
	}
	return row, err
}

// SetMonitoringSetting writes the singleton and returns what is stored.
func (r *Repo) SetMonitoringSetting(ctx context.Context, clusterSeconds, querySeconds int, updatedBy db.UUID) (model.MonitoringSetting, error) {
	now := time.Now().UTC()
	by := modelUUIDPtr(updatedBy)
	row := model.MonitoringSetting{
		ID:                 true,
		ClusterPollSeconds: clusterSeconds,
		QueryPollSeconds:   querySeconds,
		UpdatedBy:          by,
		UpdatedAt:          now,
	}
	if err := r.Users.db.WithContext(ctx).Select("*").Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"cluster_poll_seconds": clusterSeconds,
			"query_poll_seconds":   querySeconds,
			"updated_by":           by,
			"updated_at":           now,
		}),
	}).Create(&row).Error; err != nil {
		return model.MonitoringSetting{}, err
	}
	// The write has committed: a failed reread must not read as a failed save.
	return row, nil
}
