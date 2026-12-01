package database

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestSeedRolePermissionsPreservesRevokedDefaults(t *testing.T) {
	previousDB := DB
	mock := setupUserRoleMigrationDBMock(t)
	t.Cleanup(func() { DB = previousDB })
	for _, newPermission := range []bool{false, true} {
		seed := permissionSeed{
			db:                    DB,
			existingRoleIDs:       map[uint]bool{3: true},
			existingPermissionIDs: map[uint]bool{5: !newPermission},
		}
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT .* FROM .roles.*FOR UPDATE").
			WithArgs("competition_manager", 1).
			WillReturnRows(sqlmock.NewRows([]string{"id", "role_code"}).AddRow(3, "competition_manager"))
		mock.ExpectQuery("SELECT .* FROM .permissions.").
			WithArgs("award:audit").
			WillReturnRows(sqlmock.NewRows([]string{"id", "code"}).AddRow(5, "award:audit"))
		mock.ExpectQuery("SELECT .* FROM .role_permissions.").
			WithArgs(uint(3)).WillReturnRows(sqlmock.NewRows([]string{"permission_id"}))
		if newPermission {
			mock.ExpectExec("INSERT INTO .role_permissions.").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec("UPDATE .roles. SET .permission_version.=permission_version \\+ 1").WillReturnResult(sqlmock.NewResult(0, 1))
		}
		mock.ExpectCommit()
		seed.grantRolePermissionsByCode("competition_manager", []string{"award:audit"})
		require.NoError(t, seed.err)
		require.NoError(t, mock.ExpectationsWereMet())
	}
}
