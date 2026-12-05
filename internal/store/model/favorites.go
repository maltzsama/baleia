package model

import "time"

// Favorite is the favorites table: one item a person marked in one workspace.
// ResourceID names a row of the kind's own table, so it has no foreign key;
// the API answers only for items its reader can still see (#1213).
type Favorite struct {
	UserID      UUID       `gorm:"column:user_id;primaryKey;not null"`
	WorkspaceID UUID       `gorm:"column:workspace_id;primaryKey;not null"`
	Kind        Text       `gorm:"column:kind;primaryKey;not null;size:32"`
	ResourceID  UUID       `gorm:"column:resource_id;primaryKey;not null"`
	CreatedAt   time.Time  `gorm:"column:created_at;not null;default:CURRENT_TIMESTAMP(3)"`
	User        *User      `gorm:"foreignKey:UserID;references:ID;constraint:OnDelete:CASCADE"`
	Workspace   *Workspace `gorm:"foreignKey:WorkspaceID;references:ID;constraint:OnDelete:CASCADE"`
}

func (Favorite) TableName() string { return "favorites" }
