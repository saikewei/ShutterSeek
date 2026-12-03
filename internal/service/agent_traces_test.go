package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
)

func TestAgentTraceService_ListTraces(t *testing.T) {
	// 1) Nil redis gracefully returns RedisOK=false without panic.
	nilSvc := NewAgentTraceService(nil)
	nilRes := nilSvc.ListTraces(context.Background(), AgentTraceQuery{})
	if nilRes.RedisOK || len(nilRes.Items) != 0 {
		t.Fatalf("expected RedisOK=false and empty items, got %+v", nilRes)
	}

	// 2) Seed traces + malformed entry into miniredis.
	mr := miniredis.RunT(t)
	rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	defer rdb.Close()

	rec1, _ := json.Marshal(AgentTraceRecord{
		ID:               "turn-1",
		ConvKey:          "dm:1001",
		Scope:            "admin",
		Status:           "ok",
		DurationMS:       4000,
		UserMessage:      "找海边日落",
		Reply:            "挑了 2 张",
		LLMCalls:         2,
		VisionCalls:      1,
		ToolCalls:        2,
		PromptTokens:     300,
		CompletionTokens: 100,
		TotalTokens:      400,
		Steps: []AgentTraceStep{
			{Seq: 1, Kind: "tool", Name: "search_photos"},
			{Seq: 2, Kind: "tool", Name: "inspect_photos"},
		},
	})
	rec2, _ := json.Marshal(AgentTraceRecord{
		ID:               "turn-2",
		ConvKey:          "group:2002",
		Scope:            "public",
		Status:           "error",
		DurationMS:       2000,
		UserMessage:      "夜景",
		Error:            "timeout",
		LLMCalls:         1,
		ToolCalls:        1,
		PromptTokens:     100,
		CompletionTokens: 20,
		TotalTokens:      120,
		Steps: []AgentTraceStep{
			{Seq: 1, Kind: "tool", Name: "search_photos"},
		},
	})

	ctx := context.Background()
	rdb.RPush(ctx, agentTracesRedisKey, string(rec1), "{bad-json", string(rec2))

	svc := NewAgentTraceService(rdb)
	all := svc.ListTraces(ctx, AgentTraceQuery{})
	if !all.RedisOK || all.Total != 2 || len(all.Items) != 2 {
		t.Fatalf("unexpected all result: %+v", all)
	}
	if all.Summary.TotalTurns != 2 || all.Summary.OKTurns != 1 || all.Summary.ErrorTurns != 1 {
		t.Fatalf("unexpected summary counts: %+v", all.Summary)
	}
	if all.Summary.AvgDurationMS != 3000 || all.Summary.TotalTokens != 520 || all.Summary.TotalVisionCalls != 1 {
		t.Fatalf("unexpected summary totals: %+v", all.Summary)
	}
	if all.Summary.ToolCounts["search_photos"] != 2 || all.Summary.ToolCounts["inspect_photos"] != 1 {
		t.Fatalf("unexpected tool counts: %+v", all.Summary.ToolCounts)
	}

	// Filter by scope, status, and keyword
	byScope := svc.ListTraces(ctx, AgentTraceQuery{Scope: "admin"})
	if byScope.Total != 1 || byScope.Items[0].ID != "turn-1" {
		t.Fatalf("scope filter failed: %+v", byScope)
	}
	byStatus := svc.ListTraces(ctx, AgentTraceQuery{Status: "error"})
	if byStatus.Total != 1 || byStatus.Items[0].ID != "turn-2" {
		t.Fatalf("status filter failed: %+v", byStatus)
	}
	byKW := svc.ListTraces(ctx, AgentTraceQuery{Q: "INSPECT_PHOTOS"})
	if byKW.Total != 1 || byKW.Items[0].ID != "turn-1" {
		t.Fatalf("keyword filter failed: %+v", byKW)
	}

	// Pagination
	paged := svc.ListTraces(ctx, AgentTraceQuery{Limit: 1, Offset: 1})
	if paged.Total != 2 || len(paged.Items) != 1 || paged.Items[0].ID != "turn-2" {
		t.Fatalf("pagination failed: %+v", paged)
	}
}
