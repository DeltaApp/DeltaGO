package auth

import (
	"github.com/gin-gonic/gin"
)

// TODO: implement actual login logic
func loginHandler(c *gin.Context) {
	// Handle login logic here
	c.JSON(200, gin.H{
		"message": "Login successful",
	})
}
