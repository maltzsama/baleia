package repo

import (
	"github.com/maltzsama/baleia/internal/store/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The rows of setup_locks, one per task that only one transaction at a time
// may run.
const (
	firstAdminSetupLock     = "first_admin"
	catalogRegistrationLock = "catalog_registration"
)

// lockNamedRow locks the row of setup_locks named name until tx's transaction
// ends, creating it when it is missing (ADR 0020: no advisory lock). Neither
// statement is a plain read, so on MySQL and MariaDB the transaction's snapshot
// does not start before the lock is held.
func lockNamedRow(tx *gorm.DB, name string) error {
	row := model.SetupLock{Name: name}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return err
	}
	return tx.Clauses(forUpdate).Where("name = ?", name).First(&row).Error
}
