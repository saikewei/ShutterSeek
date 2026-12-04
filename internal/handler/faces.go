package handler

import (
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"shutterseek/internal/service"
)

func (h *Handler) RegisterFaces(admin *gin.RouterGroup) {
	faces := admin.Group("/admin/faces")
	faces.GET("/capabilities", func(c *gin.Context) { c.JSON(200, gin.H{"enabled": h.FaceSvc != nil}) })
	faces.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if h.FaceSvc == nil {
			c.AbortWithStatusJSON(404, gin.H{"error": "人物管理未启用"})
			return
		}
		c.Next()
	})
	faces.GET("/status", h.faceStatus)
	faces.POST("/runs", h.faceStart)
	faces.POST("/runs/:id/control", h.faceControl)
	faces.GET("/runs/:id/failures", h.faceFailures)
	faces.GET("/cards", h.faceCards)
	faces.GET("/boxes", h.faceBoxes)
	faces.GET("/crops/:id", h.faceCrop)
	faces.POST("/review", h.faceReview)
	faces.POST("/undo/:id", h.faceUndo)
	faces.PATCH("/people/:id", h.faceUpdatePerson)
	faces.GET("/photos", h.facePersonPhotos)
}

func faceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrFaceInvalid):
		c.JSON(400, gin.H{"error": "请检查人物操作和查询条件"})
	case errors.Is(err, service.ErrFaceConflict):
		c.JSON(409, gin.H{"error": "数据已更新，请刷新后重试"})
	case errors.Is(err, service.ErrFaceOffline):
		c.JSON(503, gin.H{"error": "人脸推理服务暂不可用"})
	case errors.Is(err, pgx.ErrNoRows), errors.Is(err, os.ErrNotExist):
		c.JSON(404, gin.H{"error": "找不到该人脸或照片"})
	default:
		c.JSON(500, gin.H{"error": "人物管理暂不可用，请检查数据库配置后重试"})
	}
}

func (h *Handler) faceStatus(c *gin.Context) {
	total, run, online, err := h.FaceSvc.Dashboard(c.Request.Context())
	if err != nil {
		faceError(c, err)
		return
	}
	c.JSON(200, gin.H{"public_total": total, "run": run, "online": online})
}

func (h *Handler) faceStart(c *gin.Context) {
	var req struct {
		Retry       int64 `json:"retry_run"`
		ClusterOnly bool  `json:"cluster_only"`
	}
	if c.ShouldBindJSON(&req) != nil {
		faceError(c, service.ErrFaceInvalid)
		return
	}
	id, err := h.FaceSvc.StartScan(c.Request.Context(), req.Retry, req.ClusterOnly)
	if err != nil {
		faceError(c, err)
		return
	}
	c.JSON(202, gin.H{"id": id})
}

func (h *Handler) faceControl(c *gin.Context) {
	var req struct {
		Action string `json:"action"`
	}
	if c.ShouldBindJSON(&req) != nil || mustParseInt64(c.Param("id")) <= 0 {
		faceError(c, service.ErrFaceInvalid)
		return
	}
	if err := h.FaceSvc.ControlScan(c.Request.Context(), mustParseInt64(c.Param("id")), req.Action); err != nil {
		faceError(c, err)
		return
	}
	c.Status(204)
}

func (h *Handler) faceFailures(c *gin.Context) {
	rows, err := h.FaceSvc.Failures(c.Request.Context(), mustParseInt64(c.Param("id")), mustParseInt64(c.Query("after")))
	if err != nil {
		faceError(c, err)
		return
	}
	c.JSON(200, rows)
}

func (h *Handler) faceCards(c *gin.Context) {
	result, err := h.FaceSvc.Cards(c.Request.Context(), c.Query("kind"), mustParseInt64(c.Query("after")))
	if err != nil {
		faceError(c, err)
		return
	}
	c.JSON(200, result)
}

func (h *Handler) faceBoxes(c *gin.Context) {
	rows, err := h.FaceSvc.Boxes(c.Request.Context(), c.Query("kind"), mustParseInt64(c.Query("id")), mustParseInt64(c.Query("run")), mustParseInt64(c.Query("after")))
	if err != nil {
		faceError(c, err)
		return
	}
	c.JSON(200, rows)
}

func (h *Handler) faceCrop(c *gin.Context) {
	data, err := h.FaceSvc.Crop(c.Request.Context(), mustParseInt64(c.Param("id")))
	if err != nil {
		faceError(c, err)
		return
	}
	c.Data(http.StatusOK, "image/jpeg", data)
}

func (h *Handler) faceReview(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	var req service.FaceReviewRequest
	if c.ShouldBindJSON(&req) != nil {
		faceError(c, service.ErrFaceInvalid)
		return
	}
	id, err := h.FaceSvc.Review(c.Request.Context(), c.GetInt64("user_id"), req)
	if err != nil {
		faceError(c, err)
		return
	}
	c.JSON(200, gin.H{"edit_id": id})
}

func (h *Handler) faceUndo(c *gin.Context) {
	if err := h.FaceSvc.Undo(c.Request.Context(), c.GetInt64("user_id"), mustParseInt64(c.Param("id"))); err != nil {
		faceError(c, err)
		return
	}
	c.Status(204)
}

func (h *Handler) faceUpdatePerson(c *gin.Context) {
	var req struct {
		Name  string `json:"name"`
		Cover int64  `json:"cover"`
	}
	if c.ShouldBindJSON(&req) != nil {
		faceError(c, service.ErrFaceInvalid)
		return
	}
	if err := h.FaceSvc.UpdatePerson(c.Request.Context(), mustParseInt64(c.Param("id")), req.Name, req.Cover); err != nil {
		faceError(c, err)
		return
	}
	c.Status(204)
}

func (h *Handler) facePersonPhotos(c *gin.Context) {
	var people []int64
	seen := map[int64]bool{}
	for _, part := range strings.Split(c.Query("people"), ",") {
		id := mustParseInt64(part)
		if id <= 0 {
			faceError(c, service.ErrFaceInvalid)
			return
		}
		if !seen[id] {
			people = append(people, id)
			seen[id] = true
		}
	}
	var from, to, until time.Time
	var after int64
	var err error
	if value := c.Query("from"); value != "" {
		from, err = time.ParseInLocation("2006-01-02", value, cstZone)
		if err != nil {
			faceError(c, service.ErrFaceInvalid)
			return
		}
	}
	if value := c.Query("to"); value != "" {
		to, err = time.ParseInLocation("2006-01-02", value, cstZone)
		if err != nil || !from.IsZero() && to.Before(from) {
			faceError(c, service.ErrFaceInvalid)
			return
		}
		to = to.AddDate(0, 0, 1)
	}
	if cursor := c.Query("cursor"); cursor != "" {
		date, id, ok := strings.Cut(cursor, "|")
		until, err = time.Parse(time.RFC3339Nano, date)
		after, _ = strconv.ParseInt(id, 10, 64)
		if !ok || err != nil || after <= 0 {
			faceError(c, service.ErrFaceInvalid)
			return
		}
	}
	rows, err := h.FaceSvc.PersonPhotos(c.Request.Context(), people, mustParseInt64(c.Query("album_id")), from, to, until, after)
	if err != nil {
		faceError(c, err)
		return
	}
	next := ""
	if len(rows) > 48 {
		rows = rows[:48]
		last := rows[47]
		next = last.TakenAt.Format(time.RFC3339Nano) + "|" + strconv.FormatInt(last.ID, 10)
	}
	c.JSON(200, gin.H{"items": rows, "next_cursor": next})
}
