package routes

import (
	"CompeManage_backend/utils"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAdvisorRoutesRegisterAndRequireAuthentication(t *testing.T) {
	r := gin.New()
	require.NotPanics(t, func() { SetupRoutes(r) })
	for _, path := range []string{"/api/award/advisor/list", "/api/award/advisor/7", "/api/award/7/changes"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		require.Equal(t, 401, w.Code)
	}
}

func TestStudentSupplementRequestIDOnAuthenticationError(t *testing.T) {
	r := gin.New()
	SetupRoutes(r)
	for _, id := range []string{"", "0123456789abcdef0123456789abcdef", strings.Repeat("a", 128)} {
		req := httptest.NewRequest("POST", "/api/award/student/supplement", nil)
		req.Header.Set(utils.RequestIDHeader, id)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, 401, w.Code)
		got := w.Header().Get(utils.RequestIDHeader)
		if len(id) == 32 {
			require.Equal(t, id, got)
		} else {
			require.Regexp(t, `^[0-9a-f]{32}$`, got)
		}
	}
}

func TestRegistrationReviewAndFileRequestIDsBeforeAuthentication(t *testing.T) {
	r := gin.New()
	SetupRoutes(r)
	for _, route := range []struct{ method, path string }{
		{"POST", "/api/reg/submit"},
		{"PUT", "/api/reg/resubmit"},
		{"PUT", "/api/reg/work-submit"},
		{"POST", "/api/review/submit"},
		{"GET", "/api/review/my/works"},
		{"GET", "/api/award/student/my-awards"},
		{"GET", "/api/file/download/work/example.zip"},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(route.method, route.path, nil))
		require.Equal(t, 401, w.Code, route.path)
		require.Regexp(t, `^[0-9a-f]{32}$`, w.Header().Get(utils.RequestIDHeader), route.path)
	}
}
