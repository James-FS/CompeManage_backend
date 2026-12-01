package database

import (
	"CompeManage_backend/models"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func applyCollegeAdvisorDefaults(db *gorm.DB) error {
	const name = "20261202_college_advisor_award_defaults"
	codes := []string{"award:advisor:list", "award:advisor:update"}
	return db.Transaction(func(tx *gorm.DB) error {
		var role models.Role
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("role_code = ?", "college_admin").First(&role).Error; err != nil {
			return err
		}
		var defined int64
		if err := tx.Model(&models.Permission{}).Where("code IN ?", codes).Count(&defined).Error; err != nil {
			return err
		}
		if defined != int64(len(codes)) {
			return fmt.Errorf("指导获奖权限定义不完整")
		}

		var marker models.PermissionDefaultsMigration
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&marker, "name = ?", name).Error; err == nil {
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := tx.Create(&models.PermissionDefaultsMigration{Name: name, AppliedAt: time.Now()}).Error; err != nil {
			return err
		}
		seed := permissionSeed{db: tx}
		seed.grantRolePermissionsByCode(role.RoleCode, codes)
		return seed.err
	})
}
