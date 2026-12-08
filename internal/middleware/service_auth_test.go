package middleware

import (
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestServiceAuthRequiresDedicatedNonemptyCredential(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, configured := range []string{"", strings.Repeat("s", 32)} {
		r := gin.New()
		r.Use(ServiceAuth(configured))
		r.GET("/private", func(c *gin.Context) { c.Status(204) })
		for _, header := range []string{"", "Bearer jwt-for-an-admin", "Bearer " + strings.Repeat("s", 32)} {
			req := httptest.NewRequest("GET", "/private", nil)
			req.Header.Set("Authorization", header)
			res := httptest.NewRecorder()
			r.ServeHTTP(res, req)
			want := 401
			if len(configured) >= 32 && header == "Bearer "+configured {
				want = 204
			}
			if res.Code != want {
				t.Errorf("unexpected service auth status %d wanted %d", res.Code, want)
			}
		}
	}
}
