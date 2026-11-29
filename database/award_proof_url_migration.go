package database

import (
	"fmt"
	"regexp"

	"gorm.io/gorm"
)

var mysqlIdentifier = regexp.MustCompile(`^[a-zA-Z0-9_]+$`)

// MigrateAwardProofURL widens the existing column ahead of an application upgrade.
func MigrateAwardProofURL(db *gorm.DB) error {
	var column struct {
		ColumnType   string
		IsNullable   string
		DefaultValue *string
		Extra        string
		Comment      string
		Charset      string
		Collation    string
		IsIndexed    bool
	}
	result := db.Raw(`SELECT c.COLUMN_TYPE, c.IS_NULLABLE, c.COLUMN_DEFAULT AS default_value,
		c.EXTRA, c.COLUMN_COMMENT AS comment, c.CHARACTER_SET_NAME AS charset,
		c.COLLATION_NAME AS collation,
		EXISTS (SELECT 1 FROM information_schema.STATISTICS s
			WHERE s.TABLE_SCHEMA = c.TABLE_SCHEMA AND s.TABLE_NAME = c.TABLE_NAME
			AND s.COLUMN_NAME = c.COLUMN_NAME) AS is_indexed
		FROM information_schema.COLUMNS c
		WHERE c.TABLE_SCHEMA = DATABASE() AND c.TABLE_NAME = 'awards' AND c.COLUMN_NAME = 'proof_url'`).Scan(&column)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("当前数据库缺少 awards.proof_url，请核对数据库名称")
	}
	if column.IsNullable != "YES" || column.DefaultValue != nil || column.Extra != "" ||
		column.Comment != "获奖证明文件URL" || column.IsIndexed {
		return fmt.Errorf("awards.proof_url 的定义与模型预期不符，请先检查 SHOW CREATE TABLE awards")
	}
	if column.ColumnType == "text" {
		return nil
	}
	if column.ColumnType != "varchar(255)" || !mysqlIdentifier.MatchString(column.Charset) || !mysqlIdentifier.MatchString(column.Collation) {
		return fmt.Errorf("awards.proof_url 的类型或字符集与迁移预期不符，请先检查 SHOW CREATE TABLE awards")
	}
	return db.Exec(fmt.Sprintf(`ALTER TABLE awards MODIFY COLUMN proof_url
		TEXT CHARACTER SET %s COLLATE %s NULL COMMENT '获奖证明文件URL'`, column.Charset, column.Collation)).Error
}
