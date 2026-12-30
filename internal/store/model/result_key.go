package model

import "time"

// QueryResultKey is the query_result_keys table: the sealed data key of one
// stored result object (internal/resultstore). Nothing references it and it
// references nothing, so it never travels with the query history, whose cold
// copies outlive the results.
type QueryResultKey struct {
	ObjectKey Text      `gorm:"column:object_key;primaryKey;not null;size:255"`
	KeyEnc    Text      `gorm:"column:key_enc;not null;size:255"`
	CreatedAt time.Time `gorm:"column:created_at;not null;index"`
}

func (QueryResultKey) TableName() string { return "query_result_keys" }
