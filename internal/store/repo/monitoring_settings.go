package repo

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/store/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// defaultPollSeconds is the interval of a row nobody has saved.
const defaultPollSeconds = 30

// monitoringLockTimeout bounds one locked section: the schedule calls in it
// and a restore after a failure.
const monitoringLockTimeout = time.Minute

// GetMonitoringSetting returns the Lens poll intervals or db.ErrNoRows when
// nothing has created the row yet (treat that as the defaults).
func (r *Repo) GetMonitoringSetting(ctx context.Context) (model.MonitoringSetting, error) {
	var row model.MonitoringSetting
	err := r.Users.db.WithContext(ctx).Where("id = ?", true).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return model.MonitoringSetting{}, db.ErrNoRows
	}
	return row, err
}

// MonitoringSave writes the intervals of the row LockMonitoringSetting holds
// and returns what it stored.
type MonitoringSave func(clusterSeconds, querySeconds int, updatedBy db.UUID) (model.MonitoringSetting, error)

// LockMonitoringSetting runs fn while holding the settings row's lock, in one
// transaction: cur is the row as read under the lock, and save writes it. A
// settings save and the worker's boot reconciliation both go through here, so
// neither can read the intervals, move the schedules and write over the other
// halfway. When fn returns an error the transaction rolls back and the row is
// as it was.
//
// The transaction does not follow ctx's cancellation: a canceled request would
// roll it back and release the lock while fn is still putting the schedules
// back, and a second section could then run before that restore lands. It has
// its own deadline instead, so a stuck section cannot hold the lock forever.
// fn receives that same context: everything it does that must finish while the
// lock is held, such as moving the schedules, has to run on it, so the work
// ends no later than the lock does.
func (r *Repo) LockMonitoringSetting(ctx context.Context, fn func(ctx context.Context, cur model.MonitoringSetting, save MonitoringSave) error) error {
	txCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), monitoringLockTimeout)
	defer cancel()
	return r.Users.db.WithContext(txCtx).Transaction(func(tx *gorm.DB) error {
		seed := model.MonitoringSetting{ID: true, ClusterPollSeconds: defaultPollSeconds, QueryPollSeconds: defaultPollSeconds}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
			return err
		}
		var row model.MonitoringSetting
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", true).First(&row).Error; err != nil {
			return err
		}
		return fn(txCtx, row, func(clusterSeconds, querySeconds int, updatedBy db.UUID) (model.MonitoringSetting, error) {
			now := time.Now().UTC()
			by := modelUUIDPtr(updatedBy)
			if err := tx.Model(&model.MonitoringSetting{}).Where("id = ?", true).Updates(map[string]any{
				"cluster_poll_seconds": clusterSeconds,
				"query_poll_seconds":   querySeconds,
				"updated_by":           by,
				"updated_at":           now,
			}).Error; err != nil {
				return model.MonitoringSetting{}, err
			}
			row.ClusterPollSeconds, row.QueryPollSeconds, row.UpdatedBy, row.UpdatedAt = clusterSeconds, querySeconds, by, &now
			return row, nil
		})
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}
