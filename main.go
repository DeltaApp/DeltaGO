package main

import (
	"log"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/routes"
)

func main() {
	// Create a Gin router with default middleware (logger and recovery)
	r := gin.Default()
	r.SetTrustedProxies(nil)
	r.TrustedPlatform = gin.PlatformCloudflare

	// Setup application routes
	routes.GetRoutes(r)

	// Start server on port 8080 (default)
	// Server will listen on 0.0.0.0:8080 (localhost:8080 on Windows)
	if err := r.Run(); err != nil {
		log.Fatalf("failed to run server: %v", err)
	}
}
