package models

import "time"

// PermissionDefaultsMigration records a default grant that may only run once.
type PermissionDefaultsMigration struct {
	Name      string `gorm:"size:120;primaryKey"`
	AppliedAt time.Time
}
