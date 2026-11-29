package controllers

import (
	"CompeManage_backend/models"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestStudentAwardWithdrawalMySQL(t *testing.T) {
	db := newAwardMySQLTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.Notice{}, &models.CompDeclaration{}, &models.Summary{}))
	college := models.College{Name: "撤回测试学院", IsValid: true}
	require.NoError(t, db.Create(&college).Error)
	student := models.User{Username: "WD001", Realname: "提交学生", College: college.Name, IdentityType: "student"}
	teammate := models.User{Username: "WD002", Realname: "团队成员", College: college.Name, IdentityType: "student"}
	teacher := models.User{Username: "WD003", Realname: "指导教师", College: college.Name, IdentityType: "staff"}
	for _, user := range []*models.User{&student, &teammate, &teacher} {
		require.NoError(t, db.Create(user).Error)
	}
	proof := models.FileRecord{BizType: "award_cert", FileHash: "11234567890123456789012345678901", OriginalName: "proof.pdf", UploaderID: student.ID, StoragePath: "/static/temp/proof.pdf"}
	require.NoError(t, db.Create(&proof).Error)
	proofURL := buildDownloadURL(proof.BizType, proof.FileHash, proof.OriginalName)
	secondProof := models.FileRecord{BizType: "award_cert", FileHash: "21234567890123456789012345678901", OriginalName: "名单.pdf", UploaderID: student.ID, StoragePath: "/static/temp/withdrawal-mysql-test-secondary.pdf"}
	privateProof := models.FileRecord{BizType: "award_cert", FileHash: "31234567890123456789012345678901", OriginalName: "private.pdf", UploaderID: teacher.ID, StoragePath: "/static/temp/withdrawal-mysql-test-private.pdf"}
	for _, file := range []*models.FileRecord{&secondProof, &privateProof} {
		require.NoError(t, db.Create(file).Error)
	}
	secondURL := buildDownloadURL(secondProof.BizType, secondProof.FileHash, secondProof.OriginalName)
	privateURL := buildDownloadURL(privateProof.BizType, privateProof.FileHash, privateProof.OriginalName)

	invoke := func(handler gin.HandlerFunc, method, path, role string, userID, awardID uint, body map[string]interface{}) *httptest.ResponseRecorder {
		var raw []byte
		if body != nil {
			var err error
			raw, err = json.Marshal(body)
			require.NoError(t, err)
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(method, path, bytes.NewReader(raw))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(awardID)}}
		c.Set("role_code", role)
		c.Set("user_id", userID)
		handler(c)
		return w
	}

	for _, tc := range []struct {
		name          string
		code          string
		formalReg     bool
		afterWithdraw int8
		afterResubmit int8
	}{
		{name: "synthetic registration", code: "WD-X1", afterWithdraw: models.RegistrationSupplementWithdrawn, afterResubmit: models.RegistrationSupplementPending},
		{name: "existing formal registration", code: "WD-X2", formalReg: true, afterWithdraw: 1, afterResubmit: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			comp := models.CompDirectory{CompCode: tc.code, CompName: "撤回测试赛 " + tc.code, CompLevel: "校级", ManagerID: teacher.ID, Year: 2026}
			require.NoError(t, db.Create(&comp).Error)
			if tc.formalReg {
				reg := models.Register{CompID: comp.ID, LeaderID: student.ID, TeamName: "正式报名", Status: 1, AdvisorInfo: "{}"}
				require.NoError(t, db.Create(&reg).Error)
			}
			body := map[string]interface{}{
				"comp_id": comp.ID, "team_name": "撤回测试项目", "participation_type": "team",
				"award_category": "校级", "award_level": "校级一等奖", "award_name": "一等奖", "award_date": "2026-05-12", "proof_url": proofURL,
				"advisors": []map[string]string{{"username": teacher.Username, "name": teacher.Realname, "college": college.Name}},
				"members": []map[string]interface{}{
					{"name": student.Realname, "student_id": student.Username, "college": college.Name, "phone": "13800000001", "is_leader": true},
					{"name": teammate.Realname, "student_id": teammate.Username, "college": college.Name, "phone": "13800000002"},
				},
			}
			submitPath := "/api/award/student/supplement"
			if !tc.formalReg {
				body["proof_urls"] = []string{proofURL, proofURL, proofURL, proofURL, proofURL, proofURL}
				w := invoke(SubmitStudentAwardSupplement, "POST", submitPath, "student", student.ID, 0, body)
				require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
				require.Contains(t, w.Body.String(), "最多可提交5份")
				body["proof_urls"] = []string{proofURL, privateURL}
				w = invoke(SubmitStudentAwardSupplement, "POST", submitPath, "student", student.ID, 0, body)
				require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
				require.Contains(t, w.Body.String(), "请使用本人上传")
				body["proof_urls"] = []string{proofURL, secondURL}
				delete(body, "proof_url")
			}
			w := invoke(SubmitStudentAwardSupplement, "POST", submitPath, "student", student.ID, 0, body)
			require.Equal(t, 200, w.Code, w.Body.String())
			var award models.Award
			require.NoError(t, db.Where("comp_id = ?", comp.ID).First(&award).Error)
			require.NotNil(t, award.SubmittedBy)
			require.Equal(t, student.ID, *award.SubmittedBy)
			if !tc.formalReg {
				require.Equal(t, []string{proofURL, secondURL}, award.ProofAttachments())
				require.True(t, canAccessAwardProof(t.Context(), teammate.ID, &UserAccessScope{UserID: teammate.ID, RoleCode: "student"}, secondProof))
				require.False(t, canAccessAwardProof(t.Context(), teacher.ID+100, &UserAccessScope{UserID: teacher.ID + 100, RoleCode: "student"}, secondProof))
				removed, err := deleteUnlinkedFile(t.Context(), student.ID, secondProof.FileHash, secondProof.BizType)
				require.NoError(t, err)
				require.False(t, removed, "secondary proof remains linked")
				controlRemoved, err := deleteUnlinkedFile(t.Context(), teacher.ID, privateProof.FileHash, privateProof.BizType)
				require.NoError(t, err)
				require.True(t, controlRemoved, "unused file can still be cleaned up")
				// A pre-upgrade, untouched submission has no stored actor.
				require.NoError(t, db.Model(&award).UpdateColumn("submitted_by", nil).Error)
				require.NoError(t, db.First(&award, award.ID).Error)
				require.Nil(t, award.SubmittedBy)
			}
			awardID, regID := award.ID, award.RegID
			withdrawPath := fmt.Sprintf("/api/award/student/%d/withdraw", awardID)
			withdraw := func(userID uint, version time.Time) *httptest.ResponseRecorder {
				return invoke(WithdrawStudentAward, "PUT", withdrawPath, "student", userID, awardID, map[string]interface{}{"update_time": version})
			}
			require.Equal(t, http.StatusNotFound, withdraw(teammate.ID, award.UpdatedAt).Code)
			require.Equal(t, http.StatusConflict, withdraw(student.ID, award.UpdatedAt.Add(-time.Second)).Code)
			oldVersion := award.UpdatedAt
			w = withdraw(student.ID, oldVersion)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Equal(t, http.StatusConflict, withdraw(student.ID, oldVersion).Code)
			require.NoError(t, db.Preload("Register").Preload("Members").Preload("Advisors").First(&award, awardID).Error)
			require.Equal(t, awardStatusWithdrawn, award.Status)
			require.NotNil(t, award.WithdrawnAt)
			require.Equal(t, proofURL, award.ProofUrl)
			require.Len(t, award.Members, 2)
			require.Len(t, award.Advisors, 1)
			require.Equal(t, tc.afterWithdraw, award.Register.Status)

			pending := "/api/award/audit/list?status=0&comp_name=" + tc.code
			w = invoke(GetAwardAuditList, "GET", pending, "school_admin", teacher.ID, 0, nil)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), `"total":0`)
			detailPath := fmt.Sprintf("/api/award/audit/detail/%d", awardID)
			w = invoke(GetAwardAuditDetail, "GET", detailPath, "school_admin", teacher.ID, awardID, nil)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), `"status":3`)
			if !tc.formalReg {
				require.Contains(t, w.Body.String(), secondURL)
			}
			auditPass := fmt.Sprintf("/api/award/audit/%d/pass", awardID)
			w = invoke(PassAwardAudit, "PUT", auditPass, "school_admin", teacher.ID, awardID, map[string]interface{}{"update_time": oldVersion})
			require.Equal(t, http.StatusConflict, w.Code, w.Body.String())

			myList := fmt.Sprintf("/api/award/student/my-awards?comp_id=%d&status=withdrawn", comp.ID)
			w = invoke(GetStudentMyAwardList, "GET", myList, "student", student.ID, 0, nil)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), `"can_manage_submission":true`)
			w = invoke(GetStudentMyAwardList, "GET", myList, "student", teammate.ID, 0, nil)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.NotContains(t, w.Body.String(), `"can_manage_submission":true`)

			body["team_name"] = "撤回后更新的项目名称"
			body["award_id"] = awardID
			body["update_time"] = oldVersion
			w = invoke(SubmitStudentAwardSupplement, "POST", submitPath, "student", student.ID, 0, body)
			require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
			body["update_time"] = award.UpdatedAt
			body["proof_urls"] = []string{secondURL, proofURL}
			w = invoke(SubmitStudentAwardSupplement, "POST", submitPath, "student", teammate.ID, 0, body)
			require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
			w = invoke(SubmitStudentAwardSupplement, "POST", submitPath, "student", student.ID, 0, body)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var count int64
			require.NoError(t, db.Model(&models.Award{}).Where("comp_id = ?", comp.ID).Count(&count).Error)
			require.EqualValues(t, 1, count)
			require.NoError(t, db.Preload("Register").First(&award, awardID).Error)
			require.Equal(t, "撤回后更新的项目名称", award.ProjectName)
			require.Equal(t, "draft", award.Status)
			require.Equal(t, regID, award.RegID)
			require.Equal(t, tc.afterResubmit, award.Register.Status)
			require.Equal(t, secondURL, award.ProofUrl)
			require.Equal(t, []string{secondURL, proofURL}, award.ProofURLs)

			advisorPath := fmt.Sprintf("/api/award/advisor/%d", awardID)
			w = invoke(UpdateAdvisorAward, "PUT", advisorPath, "teacher", teacher.ID, awardID, map[string]interface{}{
				"project_name": award.ProjectName, "award_category": award.AwardCategory, "award_name": award.AwardName,
				"award_date": "2026-05-12", "proof_url": award.ProofUrl, "update_time": award.UpdatedAt,
			})
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.NoError(t, db.First(&award, awardID).Error)
			require.Equal(t, []string{secondURL, proofURL}, award.ProofURLs, "legacy teacher clients preserve secondary proofs")
			if tc.formalReg {
				w = invoke(UpdateAdvisorAward, "PUT", advisorPath, "teacher", teacher.ID, awardID, map[string]interface{}{
					"project_name": award.ProjectName, "award_category": award.AwardCategory, "award_name": award.AwardName,
					"award_date": "2026-05-12", "proof_urls": []string{proofURL}, "update_time": award.UpdatedAt,
				})
				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				require.NoError(t, db.First(&award, awardID).Error)
				require.Equal(t, []string{proofURL}, award.ProofAttachments())
			}

			w = invoke(PassAwardAudit, "PUT", auditPass, "school_admin", teacher.ID, awardID, map[string]interface{}{"update_time": award.UpdatedAt})
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Equal(t, http.StatusConflict, withdraw(student.ID, award.UpdatedAt).Code)
		})
	}
}
