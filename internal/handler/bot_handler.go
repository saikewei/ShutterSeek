package handler

import (
	"errors"
	"net/http"
	"os"
	"strconv"

	"github.com/gin-gonic/gin"

	"shutterseek/internal/service"
)

type lazyHeaderWriter struct {
	w           http.ResponseWriter
	contentType string
	wrote       bool
}

func (l *lazyHeaderWriter) Write(p []byte) (int, error) {
	if !l.wrote {
		l.wrote = true
		l.w.Header().Set("Content-Type", l.contentType)
		l.w.Header().Set("Cache-Control", "private, max-age=86400")
	}
	return l.w.Write(p)
}

func writeBotError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrBotBadRequest),
		errors.Is(err, service.ErrEmptyQuery),
		errors.Is(err, service.ErrInvalidDateRange),
		errors.Is(err, service.ErrInvalidSort):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case errors.Is(err, service.ErrBotForbidden):
		c.JSON(http.StatusForbidden, gin.H{"error": "forbidden"})
	case errors.Is(err, service.ErrBotNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
	case errors.Is(err, service.ErrEmbedUnavailable),
		errors.Is(err, service.ErrBotUnavailable):
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "service unavailable"})
	case errors.Is(err, service.ErrEmbedInvalid):
		c.JSON(http.StatusBadGateway, gin.H{"error": "embed service invalid response"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
	}
}

// BotQueryPhotos runs structured semantic/time/album retrieval for bot callers.
// POST /api/v1/bot/photos/query
func (h *Handler) BotQueryPhotos(c *gin.Context) {
	if h.BotSvc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "service unavailable"})
		return
	}
	var req service.BotQueryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	res, err := h.BotSvc.QueryPhotos(c.Request.Context(), c.GetString("role"), c.GetString("bot_scope"), req)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// BotGetPhoto returns full metadata and visible album memberships for one photo.
// GET /api/v1/bot/photos/:id
func (h *Handler) BotGetPhoto(c *gin.Context) {
	if h.BotSvc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "service unavailable"})
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	item, err := h.BotSvc.GetPhoto(c.Request.Context(), c.GetString("role"), id)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, item)
}

// BotPhotoOriginal streams the web-viewable full-resolution photo (or extracted preview for RAW).
// GET /api/v1/bot/photos/:id/original
func (h *Handler) BotPhotoOriginal(c *gin.Context) {
	if h.BotSvc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "service unavailable"})
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}
	filePath, contentType, err := h.BotSvc.PrepareOriginal(c.Request.Context(), c.GetString("role"), id)
	if err != nil {
		writeBotError(c, err)
		return
	}

	lw := &lazyHeaderWriter{w: c.Writer, contentType: contentType}
	if err := h.BotSvc.StreamOriginal(c.Request.Context(), filePath, lw); err != nil {
		if !lw.wrote {
			if errors.Is(err, os.ErrNotExist) {
				c.JSON(http.StatusNotFound, gin.H{"error": "file not found"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read original"})
		}
		return
	}
}

// BotPhotoThumbnail returns the thumbnail image in JPEG (default, optionally resized) or WebP format.
// GET /api/v1/bot/photos/:id/thumbnail
func (h *Handler) BotPhotoThumbnail(c *gin.Context) {
	if h.BotSvc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "service unavailable"})
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}

	var maxEdge int
	if raw := c.Query("max_edge"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid max_edge"})
			return
		}
		maxEdge = n
	}
	var quality int
	if raw := c.Query("quality"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid quality"})
			return
		}
		quality = n
	}

	data, contentType, err := h.BotSvc.ReadThumbnail(
		c.Request.Context(),
		c.GetString("role"),
		id,
		c.Query("format"),
		maxEdge,
		quality,
	)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.Header("Cache-Control", "private, max-age=86400")
	c.Data(http.StatusOK, contentType, data)
}

// BotListAlbums returns visible albums with date ranges for bot query planning.
// GET /api/v1/bot/albums
func (h *Handler) BotListAlbums(c *gin.Context) {
	if h.BotSvc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "service unavailable"})
		return
	}
	items, err := h.BotSvc.ListAlbums(c.Request.Context(), c.GetString("role"))
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"items": items,
		"total": len(items),
		"scope": c.GetString("bot_scope"),
	})
}

// BotDates returns monthly or daily visible photo counts.
// GET /api/v1/bot/dates
func (h *Handler) BotDates(c *gin.Context) {
	if h.BotSvc == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "service unavailable"})
		return
	}
	var albumID int64
	if raw := c.Query("album_id"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid album_id"})
			return
		}
		albumID = n
	}
	res, err := h.BotSvc.GetDates(
		c.Request.Context(),
		c.GetString("role"),
		c.GetString("bot_scope"),
		albumID,
		c.Query("granularity"),
	)
	if err != nil {
		writeBotError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}
