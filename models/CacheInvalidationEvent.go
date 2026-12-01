package models

const (
	CompetitionListCache = "competition-list"
	DashboardCache       = "dashboard"
	NoticeListCache      = "notice-list"
)

// CacheInvalidationEvent is committed alongside the business change it represents.
type CacheInvalidationEvent struct {
	ID        uint64 `gorm:"primaryKey;autoIncrement"`
	Namespace string `gorm:"size:40;not null"`
}
