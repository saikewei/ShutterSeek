package agent

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	einocb "github.com/cloudwego/eino/callbacks"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	einohelper "github.com/cloudwego/eino/utils/callbacks"
)

var turnSeq atomic.Uint64

type modelSpanKey struct{}
type toolSpanKey struct{}

type modelSpan struct {
	step      int
	startedAt time.Time
	model     string
}

type toolSpan struct {
	name      string
	startedAt time.Time
}

// turnTracer captures per-turn Eino LLM and tool execution logs for diagnostics.
type turnTracer struct {
	id         string
	convKey    string
	scope      string
	logf       func(format string, args ...any)
	onProgress func(stage string)
	startedAt  time.Time

	mu               sync.Mutex
	llmCalls         int
	toolCalls        int
	promptTokens     int
	completionTokens int
	totalTokens      int
}

func newTurnTracer(convKey, scope string, logf func(format string, args ...any)) *turnTracer {
	if logf == nil {
		logf = log.Printf
	}
	return &turnTracer{
		id:        fmt.Sprintf("turn-%d", turnSeq.Add(1)),
		convKey:   convKey,
		scope:     scope,
		logf:      logf,
		startedAt: time.Now(),
	}
}

func (t *turnTracer) logStart(historyTurns, seenCount int, userMsg string) {
	t.logf(
		"[agent %s] start conv=%s scope=%s history_turns=%d seen=%d user=%q",
		t.id, t.convKey, t.scope, historyTurns, seenCount, truncateLog(userMsg, 200),
	)
}

func (t *turnTracer) logDone(photoIDs []int64, reply string, err error) {
	durMs := time.Since(t.startedAt).Milliseconds()
	t.mu.Lock()
	llmCalls := t.llmCalls
	toolCalls := t.toolCalls
	inTok := t.promptTokens
	outTok := t.completionTokens
	totalTok := t.totalTokens
	t.mu.Unlock()

	if err != nil {
		t.logf(
			"[agent %s] failed dur=%dms llm_calls=%d tool_calls=%d tokens(in=%d out=%d total=%d) err=%v",
			t.id, durMs, llmCalls, toolCalls, inTok, outTok, totalTok, err,
		)
		return
	}
	t.logf(
		"[agent %s] done dur=%dms llm_calls=%d tool_calls=%d tokens(in=%d out=%d total=%d) photos=%v reply=%q",
		t.id, durMs, llmCalls, toolCalls, inTok, outTok, totalTok, photoIDs, truncateLog(reply, 200),
	)
}

func (t *turnTracer) handler() einocb.Handler {
	return einohelper.NewHandlerHelper().
		ChatModel(&einohelper.ModelCallbackHandler{
			OnStart: t.onModelStart,
			OnEnd:   t.onModelEnd,
			OnError: t.onModelError,
		}).
		Tool(&einohelper.ToolCallbackHandler{
			OnStart: t.onToolStart,
			OnEnd:   t.onToolEnd,
			OnError: t.onToolError,
		}).
		Handler()
}

func (t *turnTracer) onModelStart(ctx context.Context, _ *einocb.RunInfo, input *model.CallbackInput) context.Context {
	t.mu.Lock()
	t.llmCalls++
	step := t.llmCalls
	t.mu.Unlock()

	modelName := "default"
	msgCount := 0
	toolCount := 0
	if input != nil {
		msgCount = len(input.Messages)
		toolCount = len(input.Tools)
		if input.Config != nil && strings.TrimSpace(input.Config.Model) != "" {
			modelName = strings.TrimSpace(input.Config.Model)
		}
	}

	t.logf(
		"[agent %s] llm#%d start model=%s msgs=%d tools=%d",
		t.id, step, modelName, msgCount, toolCount,
	)
	return context.WithValue(ctx, modelSpanKey{}, modelSpan{
		step:      step,
		startedAt: time.Now(),
		model:     modelName,
	})
}

func (t *turnTracer) onModelEnd(ctx context.Context, _ *einocb.RunInfo, output *model.CallbackOutput) context.Context {
	span, ok := ctx.Value(modelSpanKey{}).(modelSpan)
	var durMs int64
	if ok {
		durMs = time.Since(span.startedAt).Milliseconds()
	}

	var inTok, outTok, totalTok int
	finish := "unknown"
	toolCallCount := 0
	content := ""
	reasoning := ""

	if output != nil {
		if output.TokenUsage != nil {
			inTok = output.TokenUsage.PromptTokens
			outTok = output.TokenUsage.CompletionTokens
			totalTok = output.TokenUsage.TotalTokens
		}
		if output.Message != nil {
			content = output.Message.Content
			reasoning = output.Message.ReasoningContent
			toolCallCount = len(output.Message.ToolCalls)
			if output.Message.ResponseMeta != nil {
				if output.Message.ResponseMeta.FinishReason != "" {
					finish = output.Message.ResponseMeta.FinishReason
				}
				if output.TokenUsage == nil && output.Message.ResponseMeta.Usage != nil {
					inTok = output.Message.ResponseMeta.Usage.PromptTokens
					outTok = output.Message.ResponseMeta.Usage.CompletionTokens
					totalTok = output.Message.ResponseMeta.Usage.TotalTokens
				}
			}
		}
	}

	t.mu.Lock()
	t.promptTokens += inTok
	t.completionTokens += outTok
	t.totalTokens += totalTok
	t.mu.Unlock()

	t.logf(
		"[agent %s] llm#%d done dur=%dms finish=%s tokens(in=%d out=%d total=%d) tool_calls=%d content=%q",
		t.id, span.step, durMs, finish, inTok, outTok, totalTok, toolCallCount, truncateLog(content, 200),
	)
	if strings.TrimSpace(reasoning) != "" {
		t.logf("[agent %s]   reasoning=%q", t.id, truncateLog(reasoning, 300))
	}
	if output != nil && output.Message != nil {
		for _, tc := range output.Message.ToolCalls {
			t.logf(
				"[agent %s]   -> call %s(%s)",
				t.id, tc.Function.Name, truncateLog(tc.Function.Arguments, 600),
			)
		}
	}
	return ctx
}

func (t *turnTracer) onModelError(ctx context.Context, _ *einocb.RunInfo, err error) context.Context {
	span, ok := ctx.Value(modelSpanKey{}).(modelSpan)
	var durMs int64
	if ok {
		durMs = time.Since(span.startedAt).Milliseconds()
	}
	t.logf("[agent %s] llm#%d error dur=%dms err=%v", t.id, span.step, durMs, err)
	return ctx
}

func (t *turnTracer) onToolStart(ctx context.Context, info *einocb.RunInfo, input *tool.CallbackInput) context.Context {
	t.mu.Lock()
	t.toolCalls++
	t.mu.Unlock()

	name := resolveToolName(info)
	args := ""
	if input != nil {
		args = input.ArgumentsInJSON
	}

	t.logf("[agent %s] tool %s start args=%s", t.id, name, truncateLog(args, 600))
	if t.onProgress != nil {
		if stage := stageForTool(name); stage != "" {
			t.onProgress(stage)
		}
	}
	return context.WithValue(ctx, toolSpanKey{}, toolSpan{
		name:      name,
		startedAt: time.Now(),
	})
}

func stageForTool(toolName string) string {
	switch toolName {
	case "list_albums":
		return "照片姬正在翻看相册目录…"
	case "get_date_distribution":
		return "照片姬正在查看时间线分布…"
	case "search_photos":
		return "照片姬正在照片库里检索候选照片…"
	case "inspect_photos":
		return "照片姬正在用识图功能逐张核对候选照片，请稍等一下～"
	case "deliver_photos":
		return ""
	default:
		return "照片姬正在处理找图请求…"
	}
}

func (t *turnTracer) onToolEnd(ctx context.Context, info *einocb.RunInfo, output *tool.CallbackOutput) context.Context {
	span, ok := ctx.Value(toolSpanKey{}).(toolSpan)
	name := span.name
	if name == "" {
		name = resolveToolName(info)
	}
	var durMs int64
	if ok {
		durMs = time.Since(span.startedAt).Milliseconds()
	}

	resp := ""
	if output != nil {
		resp = output.Response
	}
	t.logf(
		"[agent %s] tool %s done dur=%dms len=%d result=%s",
		t.id, name, durMs, len(resp), truncateLog(resp, 400),
	)
	return ctx
}

func (t *turnTracer) onToolError(ctx context.Context, info *einocb.RunInfo, err error) context.Context {
	span, ok := ctx.Value(toolSpanKey{}).(toolSpan)
	name := span.name
	if name == "" {
		name = resolveToolName(info)
	}
	var durMs int64
	if ok {
		durMs = time.Since(span.startedAt).Milliseconds()
	}
	t.logf("[agent %s] tool %s error dur=%dms err=%v", t.id, name, durMs, err)
	return ctx
}

func resolveToolName(info *einocb.RunInfo) string {
	if info != nil {
		if strings.TrimSpace(info.Name) != "" {
			return strings.TrimSpace(info.Name)
		}
		if strings.TrimSpace(info.Type) != "" {
			return strings.TrimSpace(info.Type)
		}
	}
	return "tool"
}

func truncateLog(s string, maxRunes int) string {
	s = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(s)
	s = strings.TrimSpace(s)
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "...(truncated)"
}
