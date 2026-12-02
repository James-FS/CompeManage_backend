package controllers

import (
	"CompeManage_backend/models"
	"bytes"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestStudentAwardIdenticalUploadsMySQL(t *testing.T) {
	db := newAwardMySQLTestDB(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(4)
	require.NoError(t, db.AutoMigrate(&models.Notice{}, &models.CompDeclaration{}, &models.Summary{}))
	college := models.College{Name: "附件回归测试学院", IsValid: true}
	require.NoError(t, db.Create(&college).Error)
	studentA := models.User{Username: "UPLOAD01", Realname: "学生甲", College: college.Name, IdentityType: "student"}
	studentB := models.User{Username: "UPLOAD02", Realname: "学生乙", College: college.Name, IdentityType: "student"}
	for _, student := range []*models.User{&studentA, &studentB} {
		require.NoError(t, db.Create(student).Error)
	}
	competition := models.CompDirectory{CompCode: "UPLOAD", CompName: "附件回归测试赛", CompLevel: "校级", ManagerID: studentA.ID, Year: 2026}
	require.NoError(t, db.Create(&competition).Error)

	const bizType = "award_cert"
	const name = "certificate.pdf"
	content := []byte("%PDF-1.4 identical award evidence")
	oldDir := uploadDirs[bizType]
	uploadDirs[bizType] = t.TempDir()
	t.Cleanup(func() { uploadDirs[bizType] = oldDir })

	invoke := func(handler gin.HandlerFunc, req *http.Request, uid uint, params gin.Params) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request, c.Params = req, params
		c.Set("user_id", uid)
		c.Set("role_code", "student")
		handler(c)
		return w
	}
	upload := func(uid uint) *httptest.ResponseRecorder {
		body, contentType := createMultipartRequest(content, name, "file", map[string]string{"type": bizType})
		req := httptest.NewRequest(http.MethodPost, "/api/upload", body)
		req.Header.Set("Content-Type", contentType)
		return invoke(UploadFile, req, uid, nil)
	}
	attachmentURL := func(w *httptest.ResponseRecorder) string {
		t.Helper()
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var response struct {
			Data struct{ URL string } `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
		require.NotEmpty(t, response.Data.URL)
		return response.Data.URL
	}
	access := func(method, url string, uid uint) *httptest.ResponseRecorder {
		filename := strings.TrimPrefix(url, "/api/file/download/"+bizType+"/")
		params := gin.Params{{Key: "type", Value: bizType}, {Key: "filename", Value: filename}}
		if method == http.MethodDelete {
			url = "/api/file/unlinked/" + bizType + "/" + filename
			return invoke(DeleteUnlinkedUpload, httptest.NewRequest(method, url, nil), uid, params)
		}
		return invoke(DownloadFile, httptest.NewRequest(method, url, nil), uid, params)
	}
	assertDownload := func(uid uint, url string) {
		t.Helper()
		w := access(http.MethodGet, url, uid)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, content, w.Body.Bytes())
	}
	submit := func(student models.User, project, url string) *httptest.ResponseRecorder {
		t.Helper()
		payload, err := json.Marshal(map[string]interface{}{
			"comp_id": competition.ID, "team_name": project, "participation_type": "individual",
			"award_category": "校级", "award_level": "校级一等奖", "award_name": "一等奖", "award_date": "2026-06-15",
			"proof_urls": []string{url},
			"members": []map[string]interface{}{{
				"name": student.Realname, "student_id": student.Username, "college": college.Name,
				"phone": "13800000001", "is_leader": true,
			}},
		})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/award/student/supplement", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		return invoke(SubmitStudentAwardSupplement, req, student.ID, nil)
	}

	// Existing content-only URLs still resolve after new uploads of the same file.
	legacyHash := fmt.Sprintf("%x", md5.Sum(content))
	legacyPath := filepath.Join(uploadDirs[bizType], legacyHash+"_"+name)
	require.NoError(t, os.WriteFile(legacyPath, content, 0600))
	require.NoError(t, db.Create(&models.FileRecord{
		FileHash: legacyHash, OriginalName: name, BizType: bizType, UploaderID: studentA.ID,
		StoragePath: "/" + filepath.ToSlash(legacyPath), FileSize: int64(len(content)), FileExt: ".pdf",
	}).Error)
	legacyURL := buildDownloadURL(bizType, legacyHash, name)

	start := make(chan struct{})
	responses := make([]chan *httptest.ResponseRecorder, 3)
	for i, uid := range []uint{studentA.ID, studentB.ID, studentA.ID} {
		responses[i] = make(chan *httptest.ResponseRecorder, 1)
		go func() {
			<-start
			responses[i] <- upload(uid)
		}()
	}
	close(start)
	responseA, responseB, repeatA := <-responses[0], <-responses[1], <-responses[2]
	urlA, urlB := attachmentURL(responseA), attachmentURL(responseB)
	require.NotEqual(t, urlA, urlB)
	require.Equal(t, urlA, attachmentURL(repeatA))
	assertDownload(studentA.ID, legacyURL)
	assertDownload(studentA.ID, urlA)
	assertDownload(studentB.ID, urlB)
	require.Equal(t, http.StatusForbidden, access(http.MethodGet, urlA, studentB.ID).Code)
	wrongProof := submit(studentB, "项目乙", urlA)
	require.Equal(t, http.StatusBadRequest, wrongProof.Code, wrongProof.Body.String())
	require.Contains(t, wrongProof.Body.String(), "请使用本人上传")

	removed := access(http.MethodDelete, urlA, studentA.ID)
	require.Equal(t, http.StatusOK, removed.Code, removed.Body.String())
	require.Contains(t, removed.Body.String(), `"removed":true`)
	require.Equal(t, http.StatusNotFound, access(http.MethodGet, urlA, studentA.ID).Code)
	assertDownload(studentB.ID, urlB)
	require.Equal(t, urlA, attachmentURL(upload(studentA.ID)))

	resultA := submit(studentA, "项目甲", urlA)
	require.Equal(t, http.StatusOK, resultA.Code, resultA.Body.String())
	resultB := submit(studentB, "项目乙", urlB)
	require.Equal(t, http.StatusOK, resultB.Code, resultB.Body.String())
	retained := access(http.MethodDelete, urlA, studentA.ID)
	require.Equal(t, http.StatusOK, retained.Code, retained.Body.String())
	require.Contains(t, retained.Body.String(), `"removed":false`)
	assertDownload(studentA.ID, urlA)
}
