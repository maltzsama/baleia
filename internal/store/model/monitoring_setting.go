package model

import "time"

// MonitoringSetting is the singleton row of the Lens poll intervals (#1335).
// Intervals are whole seconds so the column is the same on every backend. No
// row means the packaged defaults.
type MonitoringSetting struct {
	ID                 bool      `gorm:"column:id;primaryKey;not null;default:true;check:monitoring_settings_id_check,((id = TRUE))"`
	ClusterPollSeconds int       `gorm:"column:cluster_poll_seconds;not null;default:30"`
	QueryPollSeconds   int       `gorm:"column:query_poll_seconds;not null;default:30"`
	UpdatedBy          *UUID     `gorm:"column:updated_by"`
	UpdatedAt          time.Time `gorm:"column:updated_at;not null;default:CURRENT_TIMESTAMP(3)"`
}

func (MonitoringSetting) TableName() string { return "monitoring_settings" }
