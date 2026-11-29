package middleware

import (
	"CompeManage_backend/utils"
	"crypto/rand"
	"encoding/hex"
	"regexp"

	"github.com/gin-gonic/gin"
)

var requestIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)

// RequestID uses the ID supplied by Nginx when it has the expected format.
// Direct requests can still be traced when no proxy ID is available.
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(utils.RequestIDHeader)
		if !requestIDPattern.MatchString(id) {
			var generatedID [16]byte
			rand.Read(generatedID[:])
			id = hex.EncodeToString(generatedID[:])
		}
		c.Header(utils.RequestIDHeader, id)
		c.Next()
	}
}
