package router

import (
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"

	"shutterseek/internal/handler"
	"shutterseek/internal/middleware"
)

// Setup registers all routes and returns the Gin engine.
func Setup(h *handler.Handler, thumbDir, modelsDir string) *gin.Engine {
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())

	// Public routes (no auth required)
	v1Public := r.Group("/api/v1")
	{
		v1Public.POST("/auth/login", h.Login)
		v1Public.POST("/invites/redeem", h.RedeemInvite)
		v1Public.GET("/invites/validate/:code", h.ValidateInvite)
	}

	// Authenticated routes
	v1 := r.Group("/api/v1")
	v1.Use(middleware.AuthRequired(h.AuthSvc))
	{
		v1.GET("/photos", h.ListPhotos)
		v1.GET("/photos/dates", h.PhotoDates)
		v1.GET("/photos/:id/original", h.GetOriginal)
		v1.GET("/thumbnails/:file", h.Thumbnail)
		v1.GET("/albums", h.ListAlbums)
		v1.GET("/albums/:id", h.GetAlbum)
		v1.GET("/albums/:id/dates", h.AlbumDates)
		v1.GET("/albums/:id/photos", h.ListAlbumPhotos)
		v1.GET("/search", h.Search)
		v1.GET("/auth/me", h.Me)
		v1.POST("/auth/logout", h.Logout)

		v1.GET("/creations/capabilities", h.CreationCapabilities)
		creations := v1.Group("/creations")
		creations.Use(h.CreationEnabled)
		creations.GET("/shared/:share", h.GetSharedCreation)
		creations.GET("/shared/:share/preview", h.SharedCreationPreview)
		creations.GET("/:creation/share", h.GetCreationShare)
		creations.POST("/:creation/share", h.EnableCreationShare)
		creations.DELETE("/:creation/share", h.RevokeCreationShare)
		creations.GET("", h.ListCreations)
		creations.POST("", h.CreateCreation)
		creations.GET("/:creation", h.GetCreation)
		creations.PATCH("/:creation", h.RenameCreation)
		creations.PATCH("/:creation/photos", h.UpdateCreationPhotos)
		creations.POST("/:creation/reset", h.ResetCreation)
		creations.GET("/:creation/photos/:photo", h.CreationPhotoContent)
		creations.GET("/:creation/messages", h.CreationMessages)
		creations.GET("/:creation/versions", h.CreationVersions)
		creations.POST("/:creation/runs", h.StartCreationRun)
		creations.GET("/:creation/runs/:run", h.GetCreationRun)
		creations.POST("/:creation/runs/:run/cancel", h.CancelCreationRun)
		creations.GET("/:creation/runs/:run/events", h.CreationEvents)
		creations.POST("/:creation/versions/:version/restore", h.RestoreCreationVersion)
		creations.GET("/:creation/preview", h.CreationPreview)
		creations.GET("/:creation/screenshots/:asset", h.CreationScreenshot)

		// Admin only
		admin := v1.Group("")
		admin.Use(middleware.AdminOnly())
		h.RegisterFaces(admin)
		{
			admin.POST("/albums", h.CreateAlbum)
			admin.PUT("/albums/:id", h.UpdateAlbum)
			admin.DELETE("/albums/:id", h.DeleteAlbum)
			admin.POST("/albums/:id/photos", h.BatchAddPhotos)
			admin.DELETE("/albums/:id/photos", h.BatchRemovePhotos)
			admin.DELETE("/albums/:id/photos/:photo_id", h.RemoveAlbumPhoto)
			admin.POST("/invites", h.CreateInvite)
			admin.GET("/invites", h.ListInvites)
			admin.DELETE("/invites/:id", h.DeleteInvite)
			admin.GET("/auth/logs", h.ListLogs)
			// Admin console snapshot. Registered under /admin/ on purpose: it is
			// not a resource of its own, and the flat group prefix would
			// otherwise expose it as the very generic /api/v1/stats.
			admin.GET("/admin/stats", h.AdminStats)
			admin.GET("/admin/agent-traces", h.AdminAgentTraces)
			admin.GET("/photos/range", h.PhotoRange)
			admin.POST("/photos/upload", h.Upload)
			admin.POST("/photos/upload/batch", h.UploadBatch)
		}
	}
	r.GET("/api/health", h.Health)

	// Read-only machine/bot REST + MCP routes (isolated bearer token auth).
	bot := r.Group("/api/v1/bot")
	bot.Use(middleware.BotAuthRequired(h.BotCfg))
	{
		bot.Any("/mcp", h.BotMCPHandler())
		bot.POST("/photos/query", h.BotQueryPhotos)
		bot.GET("/photos/:id", h.BotGetPhoto)
		bot.GET("/photos/:id/original", h.BotPhotoOriginal)
		bot.GET("/photos/:id/thumbnail", h.BotPhotoThumbnail)
		bot.GET("/albums", h.BotListAlbums)
		bot.GET("/dates", h.BotDates)
	}

	// Client inference model with a long cache lifetime.
	r.GET("/models/vision_encoder/model.onnx", func(c *gin.Context) {
		p := filepath.Join(modelsDir, "vision_encoder", "model.onnx")
		if _, err := os.Stat(p); err != nil {
			c.Status(http.StatusNotFound)
			return
		}
		c.Header("Cache-Control", "public, max-age=31536000, immutable")
		c.File(p)
	})

	// Thumbnails are served by h.Thumbnail inside the authenticated group. The
	// two public r.Static aliases that used to live here (/api/thumbnails and
	// /thumbnails) let anyone walk the ids and download the whole library
	// without a session, so they are gone.
	if _, err := os.Stat(thumbDir); err != nil {
		log.Printf("⚠ Thumbnails dir not found: %s", thumbDir)
	}

	// SPA frontend
	frontendDir := "frontend/dist"
	frontendExists := false
	if _, err := os.Stat(frontendDir); err == nil {
		frontendExists = true
		r.StaticFile("/", frontendDir+"/index.html")
		r.Static("/assets", frontendDir+"/assets")
		r.Static("/favicon.ico", frontendDir+"/favicon.ico")
		// onnxruntime-web wasm/mjs assets copied from public/ort into dist/ort at build time.
		ortDir := filepath.Join(frontendDir, "ort")
		if _, err := os.Stat(ortDir); err == nil {
			r.Static("/ort", ortDir)
			log.Printf("✓ ORT wasm: %s", ortDir)
		}
		log.Printf("✓ Frontend: %s", frontendDir)
	}

	r.NoRoute(func(c *gin.Context) {
		p := c.Request.URL.Path
		if strings.HasPrefix(p, "/api/") || p == "/api" {
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
			return
		}
		if frontendExists {
			c.File(frontendDir + "/index.html")
			return
		}
		c.Status(http.StatusNotFound)
	})

	return r
}
