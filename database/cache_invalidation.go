package database

import (
	"CompeManage_backend/models"

	"gorm.io/gorm"
)

var cacheNamespacesByTable = map[string][]string{
	"comp_directories":  {models.CompetitionListCache, models.DashboardCache},
	"comp_details":      {models.CompetitionListCache},
	"comp_declarations": {models.DashboardCache},
	"registers":         {models.DashboardCache},
	"awards":            {models.DashboardCache},
	"award_members":     {models.DashboardCache},
	"summaries":         {models.DashboardCache},
	"notices":           {models.NoticeListCache},
}

// InstallCacheInvalidationOutbox records ORM changes before their transaction commits.
func InstallCacheInvalidationOutbox(db *gorm.DB) error {
	const name = "compemanage:cache_invalidation_outbox"
	if err := db.Callback().Create().After("gorm:save_after_associations").
		Before("gorm:commit_or_rollback_transaction").Register(name, enqueueCacheInvalidations); err != nil {
		return err
	}
	if err := db.Callback().Update().After("gorm:save_after_associations").
		Before("gorm:commit_or_rollback_transaction").Register(name, enqueueCacheInvalidations); err != nil {
		return err
	}
	return db.Callback().Delete().After("gorm:after_delete").
		Before("gorm:commit_or_rollback_transaction").Register(name, enqueueCacheInvalidations)
}

func enqueueCacheInvalidations(tx *gorm.DB) {
	namespaces := cacheNamespacesByTable[tx.Statement.Table]
	if tx.Error != nil || tx.RowsAffected == 0 || len(namespaces) == 0 {
		return
	}
	events := make([]models.CacheInvalidationEvent, 0, len(namespaces))
	for _, namespace := range namespaces {
		events = append(events, models.CacheInvalidationEvent{Namespace: namespace})
	}
	if err := tx.Session(&gorm.Session{NewDB: true, SkipHooks: true}).Create(&events).Error; err != nil {
		tx.AddError(err)
	}
}
