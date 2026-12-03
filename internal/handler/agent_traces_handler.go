package handler

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"shutterseek/internal/service"
)

// AdminAgentTraces returns recent structured qqbot call traces and summary metrics.
// GET /api/v1/admin/agent-traces
func (h *Handler) AdminAgentTraces(c *gin.Context) {
	if h.AgentTraceSvc == nil {
		c.JSON(http.StatusOK, service.AgentTraceListResponse{
			Items: []service.AgentTraceRecord{},
			Summary: service.AgentTraceSummary{
				ToolCounts: map[string]int{},
			},
			RedisOK: false,
		})
		return
	}

	limit, _ := strconv.Atoi(c.Query("limit"))
	offset, _ := strconv.Atoi(c.Query("offset"))

	res := h.AgentTraceSvc.ListTraces(c.Request.Context(), service.AgentTraceQuery{
		Limit:  limit,
		Offset: offset,
		Scope:  c.Query("scope"),
		Status: c.Query("status"),
		Q:      c.Query("q"),
	})
	c.JSON(http.StatusOK, res)
}
