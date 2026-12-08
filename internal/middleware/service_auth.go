package middleware

import (
	"crypto/subtle"
	"github.com/gin-gonic/gin"
	"strings"
)

// A backend integration key grants only integration routes, never ERP finance.
func ServiceAuth(expected string) gin.HandlerFunc {
	return func(c *gin.Context) {
		header := c.GetHeader("Authorization")
		supplied := strings.TrimPrefix(header, "Bearer ")
		if len(expected) < 32 || !strings.HasPrefix(header, "Bearer ") || subtle.ConstantTimeCompare([]byte(supplied), []byte(expected)) != 1 {
			c.AbortWithStatusJSON(401, gin.H{"error": "service authorization required"})
			return
		}
		c.Set("service_scope", "herevemarket")
		c.Next()
	}
}
