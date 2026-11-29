package database

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMigrateAwardProofURLMySQL(t *testing.T) {
	db := newSeedMySQLTestDB(t)
	require.NoError(t, db.Exec(`CREATE TABLE awards (
		id INT PRIMARY KEY,
		proof_url VARCHAR(255) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NULL COMMENT '获奖证明文件URL'
	)`).Error)
	legacyURL := "/static/award_proofs/既有附件.pdf"
	require.NoError(t, db.Exec("INSERT INTO awards (id, proof_url) VALUES (1, ?), (2, NULL)", legacyURL).Error)

	longURL := "/api/file/download/award_proof/0123456789abcdef0123456789abcdef_" + strings.Repeat("%E8%AF%81", 40) + ".pdf"
	require.ErrorContains(t, db.Exec("INSERT INTO awards (id, proof_url) VALUES (3, ?)", longURL).Error, "Error 1406")
	require.NoError(t, MigrateAwardProofURL(db))
	require.NoError(t, db.Exec("INSERT INTO awards (id, proof_url) VALUES (3, ?)", longURL).Error)
	require.NoError(t, MigrateAwardProofURL(db))

	var urls []string
	require.NoError(t, db.Raw("SELECT IFNULL(proof_url, 'NULL') FROM awards ORDER BY id").Scan(&urls).Error)
	require.Equal(t, []string{legacyURL, "NULL", longURL}, urls)
	var definition string
	require.NoError(t, db.Raw(`SELECT CONCAT(COLUMN_TYPE, '/', COLLATION_NAME)
		FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE()
		AND TABLE_NAME = 'awards' AND COLUMN_NAME = 'proof_url'`).Scan(&definition).Error)
	require.Equal(t, "text/utf8mb4_bin", definition)
}
