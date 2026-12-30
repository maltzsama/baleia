package store

import (
	"context"

	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// HideValues returns db logging its statements without their values, for tables
// whose values must not reach a log: slow and failed queries are still
// reported.
func HideValues(db *gorm.DB) *gorm.DB {
	return db.Session(&gorm.Session{Logger: hiddenValues{db.Logger}})
}

type hiddenValues struct{ gormlogger.Interface }

// ParamsFilter is what GORM asks for the values it writes into a logged
// statement.
func (hiddenValues) ParamsFilter(_ context.Context, sql string, _ ...any) (string, []any) {
	return sql, nil
}

func (h hiddenValues) LogMode(level gormlogger.LogLevel) gormlogger.Interface {
	return hiddenValues{h.Interface.LogMode(level)}
}
