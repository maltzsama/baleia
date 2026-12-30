package model

// SetupLock is the setup_locks table: one stable row per task that only one
// transaction at a time may run, such as the first-admin setup or the
// registration of a catalog. ADR 0020 forbids advisory locks, so each
// serializes on the lock of its row instead.
type SetupLock struct {
	Name string `gorm:"column:name;primaryKey;size:64;not null"`
}

func (SetupLock) TableName() string { return "setup_locks" }
