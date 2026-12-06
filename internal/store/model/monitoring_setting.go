package model

import "time"

// MonitoringSetting is the singleton row of the Lens poll intervals (#1335).
// Intervals are whole seconds so the column is the same on every backend. The
// row is created, with the defaults and no UpdatedAt, the first time anything
// locks it; a missing row also means the defaults. The row lock is what
// serializes a settings save with the worker's boot reconciliation.
type MonitoringSetting struct {
	ID                 bool  `gorm:"column:id;primaryKey;not null;default:true;check:monitoring_settings_id_check,((id = TRUE))"`
	ClusterPollSeconds int   `gorm:"column:cluster_poll_seconds;not null;default:30"`
	QueryPollSeconds   int   `gorm:"column:query_poll_seconds;not null;default:30"`
	UpdatedBy          *UUID `gorm:"column:updated_by"`
	// UpdatedAt is nil until an administrator saves.
	UpdatedAt *time.Time `gorm:"column:updated_at;autoUpdateTime:false"`
}

func (MonitoringSetting) TableName() string { return "monitoring_settings" }
