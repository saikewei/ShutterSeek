package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	goredis "github.com/redis/go-redis/v9"

	"shutterseek/internal/service"
)

func TestAdminAgentTracesHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// Nil service returns 200 with RedisOK=false.
	hNil := &Handler{}
	wNil := httptest.NewRecorder()
	cNil, _ := gin.CreateTestContext(wNil)
	cNil.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/agent-traces", nil)
	hNil.AdminAgentTraces(cNil)
	if wNil.Code != http.StatusOK {
		t.Fatalf("nil svc status = %d, want 200", wNil.Code)
	}

	mr := miniredis.RunT(t)
	rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	raw, _ := json.Marshal(service.AgentTraceRecord{
		ID:          "turn-9",
		ConvKey:     "dm:1",
		Scope:       "admin",
		Status:      "ok",
		UserMessage: "夕阳",
	})
	rdb.LPush(cNil.Request.Context(), "qqbot:traces:v1", string(raw))

	h := &Handler{AgentTraceSvc: service.NewAgentTraceService(rdb)}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/agent-traces?scope=admin&limit=10", nil)
	h.AdminAgentTraces(c)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	var got service.AgentTraceListResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !got.RedisOK || got.Total != 1 || len(got.Items) != 1 || got.Items[0].ID != "turn-9" {
		t.Fatalf("unexpected response: %+v", got)
	}
}
