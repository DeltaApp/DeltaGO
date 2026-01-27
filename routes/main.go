package routes

import (
	"deltaapp.net/server/routes/auth"
	"github.com/gin-gonic/gin"
)

// GetRoutes will create our routes of our entire application
// this way every group of routes can be defined in their own file
// so this one won't be so messy
func GetRoutes(router *gin.Engine) {
	auth.AddAuthRoutes(router)
	{
		//v1 := router.Group("/v1")
	}
}
