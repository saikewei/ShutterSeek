package agent

import (
	"context"
	"encoding/json"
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

	"shutterseek-qqbot/internal/prompts"
	"shutterseek-qqbot/internal/state"
)

var turnSeq atomic.Uint64

type modelSpanKey struct{}
type toolSpanKey struct{}

type modelSpan struct {
	step      int
	stepIdx   int
	isVision  bool
	startedAt time.Time
	model     string
}

type toolSpan struct {
	stepIdx   int
	name      string
	startedAt time.Time
}

// TraceSink persists completed structured agent traces for admin inspection.
type TraceSink interface {
	SaveTrace(ctx context.Context, rec state.TraceRecord)
}

// turnTracer captures per-turn Eino LLM and tool execution logs and structured steps.
type turnTracer struct {
	id         string
	convKey    string
	scope      string
	logf       func(format string, args ...any)
	onProgress func(stage string)
	sink       TraceSink
	prompts    *prompts.Loader
	startedAt  time.Time

	mu               sync.Mutex
	historyTurns     int
	seenCount        int
	userMsg          string
	llmCalls         int
	visionCalls      int
	toolCalls        int
	promptTokens     int
	completionTokens int
	totalTokens      int
	steps            []state.TraceStep
}

func newTurnTracer(convKey, scope string, logf func(format string, args ...any)) *turnTracer {
	if logf == nil {
		logf = log.Printf
	}
	startedAt := time.Now()
	return &turnTracer{
		id:        fmt.Sprintf("%s-%d", startedAt.In(cstZone).Format("20060102-150405.000"), turnSeq.Add(1)),
		convKey:   convKey,
		scope:     scope,
		logf:      logf,
		startedAt: startedAt,
	}
}

func (t *turnTracer) logStart(historyTurns, seenCount int, userMsg string) {
	t.mu.Lock()
	t.historyTurns = historyTurns
	t.seenCount = seenCount
	t.userMsg = userMsg
	t.mu.Unlock()

	t.logf(
		"[agent %s] start conv=%s scope=%s history_turns=%d seen=%d user=%q",
		t.id, t.convKey, t.scope, historyTurns, seenCount, truncateLog(userMsg, 200),
	)
}

func (t *turnTracer) logDone(photoIDs []int64, reply string, err error) {
	finishedAt := time.Now()
	durMs := finishedAt.Sub(t.startedAt).Milliseconds()

	t.mu.Lock()
	llmCalls := t.llmCalls
	visionCalls := t.visionCalls
	toolCalls := t.toolCalls
	inTok := t.promptTokens
	outTok := t.completionTokens
	totalTok := t.totalTokens
	stepsCopy := make([]state.TraceStep, len(t.steps))
	for i := range t.steps {
		stepsCopy[i] = t.steps[i]
		if len(t.steps[i].ToolCalls) > 0 {
			stepsCopy[i].ToolCalls = append([]state.TraceToolCall(nil), t.steps[i].ToolCalls...)
		}
		if len(t.steps[i].InspectedPhotoIDs) > 0 {
			stepsCopy[i].InspectedPhotoIDs = append([]int64(nil), t.steps[i].InspectedPhotoIDs...)
		}
	}
	historyTurns := t.historyTurns
	seenCount := t.seenCount
	userMsg := t.userMsg
	t.mu.Unlock()

	if err != nil {
		t.logf(
			"[agent %s] failed dur=%dms llm_calls=%d tool_calls=%d tokens(in=%d out=%d total=%d) err=%v",
			t.id, durMs, llmCalls+visionCalls, toolCalls, inTok, outTok, totalTok, err,
		)
	} else if visionCalls > 0 {
		t.logf(
			"[agent %s] done dur=%dms llm_calls=%d vision_calls=%d tool_calls=%d tokens(in=%d out=%d total=%d) photos=%v reply=%q",
			t.id, durMs, llmCalls, visionCalls, toolCalls, inTok, outTok, totalTok, photoIDs, truncateLog(reply, 200),
		)
	} else {
		t.logf(
			"[agent %s] done dur=%dms llm_calls=%d tool_calls=%d tokens(in=%d out=%d total=%d) photos=%v reply=%q",
			t.id, durMs, llmCalls, toolCalls, inTok, outTok, totalTok, photoIDs, truncateLog(reply, 200),
		)
	}

	if t.sink != nil {
		status := "ok"
		errMsg := ""
		if err != nil {
			status = "error"
			errMsg = err.Error()
		}
		var photoCopy []int64
		if len(photoIDs) > 0 {
			photoCopy = append([]int64(nil), photoIDs...)
		}
		rec := state.TraceRecord{
			ID:               t.id,
			ConvKey:          t.convKey,
			Scope:            t.scope,
			Status:           status,
			StartedAt:        t.startedAt.In(cstZone).Format(time.RFC3339),
			FinishedAt:       finishedAt.In(cstZone).Format(time.RFC3339),
			DurationMS:       durMs,
			HistoryTurns:     historyTurns,
			SeenCount:        seenCount,
			UserMessage:      truncatePreserveNewlines(userMsg, 1000),
			Reply:            truncatePreserveNewlines(reply, 2000),
			Error:            errMsg,
			PhotoIDs:         photoCopy,
			LLMCalls:         llmCalls,
			VisionCalls:      visionCalls,
			ToolCalls:        toolCalls,
			PromptTokens:     inTok,
			CompletionTokens: outTok,
			TotalTokens:      totalTok,
			Steps:            stepsCopy,
		}
		saveCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		t.sink.SaveTrace(saveCtx, rec)
	}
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
	startedAt := time.Now()
	isVision := isVisionCall(ctx)
	kind := "llm"
	if isVision {
		kind = "vision"
	}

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

	t.mu.Lock()
	if isVision {
		t.visionCalls++
	} else {
		t.llmCalls++
	}
	stepNum := t.llmCalls + t.visionCalls
	stepIdx := len(t.steps)
	t.steps = append(t.steps, state.TraceStep{
		Seq:           stepIdx + 1,
		Kind:          kind,
		Name:          modelName,
		StartOffsetMS: startedAt.Sub(t.startedAt).Milliseconds(),
		Status:        "running",
		MsgCount:      msgCount,
		ToolCount:     toolCount,
	})
	t.mu.Unlock()

	t.logf(
		"[agent %s] llm#%d start model=%s msgs=%d tools=%d",
		t.id, stepNum, modelName, msgCount, toolCount,
	)
	return context.WithValue(ctx, modelSpanKey{}, modelSpan{
		step:      stepNum,
		stepIdx:   stepIdx,
		isVision:  isVision,
		startedAt: startedAt,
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
	var toolCalls []state.TraceToolCall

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
			if toolCallCount > 0 {
				toolCalls = make([]state.TraceToolCall, 0, toolCallCount)
				for _, tc := range output.Message.ToolCalls {
					toolCalls = append(toolCalls, state.TraceToolCall{
						Name:      tc.Function.Name,
						Arguments: truncatePreserveNewlines(tc.Function.Arguments, 1500),
					})
				}
			}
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
	if ok && span.stepIdx >= 0 && span.stepIdx < len(t.steps) {
		st := &t.steps[span.stepIdx]
		st.DurationMS = durMs
		st.Status = "ok"
		st.FinishReason = finish
		st.PromptTokens = inTok
		st.CompletionTokens = outTok
		st.TotalTokens = totalTok
		st.Content = truncatePreserveNewlines(content, 2000)
		st.Reasoning = truncatePreserveNewlines(reasoning, 1000)
		st.ToolCalls = toolCalls
	}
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

	t.mu.Lock()
	if ok && span.stepIdx >= 0 && span.stepIdx < len(t.steps) {
		st := &t.steps[span.stepIdx]
		st.DurationMS = durMs
		st.Status = "error"
		if err != nil {
			st.Error = err.Error()
		}
	}
	t.mu.Unlock()

	t.logf("[agent %s] llm#%d error dur=%dms err=%v", t.id, span.step, durMs, err)
	return ctx
}

func (t *turnTracer) onToolStart(ctx context.Context, info *einocb.RunInfo, input *tool.CallbackInput) context.Context {
	startedAt := time.Now()
	name := resolveToolName(info)
	args := ""
	if input != nil {
		args = input.ArgumentsInJSON
	}
	var inspectedIDs []int64
	if name == "inspect_photos" && args != "" {
		var parsed struct {
			PhotoIDs []int64 `json:"photo_ids"`
		}
		if json.Unmarshal([]byte(args), &parsed) == nil && len(parsed.PhotoIDs) > 0 {
			inspectedIDs = dedupPositiveIDs(parsed.PhotoIDs, defaultInspectLimit)
		}
	}

	t.mu.Lock()
	t.toolCalls++
	stepIdx := len(t.steps)
	t.steps = append(t.steps, state.TraceStep{
		Seq:               stepIdx + 1,
		Kind:              "tool",
		Name:              name,
		StartOffsetMS:     startedAt.Sub(t.startedAt).Milliseconds(),
		Status:            "running",
		Arguments:         truncatePreserveNewlines(args, 1500),
		InspectedPhotoIDs: inspectedIDs,
	})
	t.mu.Unlock()

	t.logf("[agent %s] tool %s start args=%s", t.id, name, truncateLog(args, 600))
	if t.onProgress != nil {
		if stage := t.stageForTool(name); stage != "" {
			t.onProgress(stage)
		}
	}
	return context.WithValue(ctx, toolSpanKey{}, toolSpan{
		stepIdx:   stepIdx,
		name:      name,
		startedAt: startedAt,
	})
}

func (t *turnTracer) stageForTool(toolName string) string {
	prog := prompts.DefaultConfig().Progress
	if t.prompts != nil {
		prog = t.prompts.Current().Progress
	}
	switch toolName {
	case "list_albums":
		return prog.ListAlbums
	case "get_date_distribution":
		return prog.GetDateDistribution
	case "search_photos":
		return prog.SearchPhotos
	case "inspect_photos":
		return prog.InspectPhotos
	case "deliver_photos":
		return ""
	default:
		return prog.DefaultTool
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

	t.mu.Lock()
	if ok && span.stepIdx >= 0 && span.stepIdx < len(t.steps) {
		st := &t.steps[span.stepIdx]
		st.DurationMS = durMs
		st.Status = "ok"
		st.ResultBytes = len(resp)
		st.Result = truncatePreserveNewlines(resp, 3000)
	}
	t.mu.Unlock()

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

	t.mu.Lock()
	if ok && span.stepIdx >= 0 && span.stepIdx < len(t.steps) {
		st := &t.steps[span.stepIdx]
		st.DurationMS = durMs
		st.Status = "error"
		if err != nil {
			st.Error = err.Error()
		}
	}
	t.mu.Unlock()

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
	return truncatePreserveNewlines(s, maxRunes)
}

func truncatePreserveNewlines(s string, maxRunes int) string {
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
