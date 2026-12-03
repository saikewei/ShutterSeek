package agent

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	flowagent "github.com/cloudwego/eino/flow/agent"
	"github.com/cloudwego/eino/flow/agent/react"
	"github.com/cloudwego/eino/schema"

	"shutterseek-qqbot/internal/config"
	"shutterseek-qqbot/internal/mcpbridge"
	"shutterseek-qqbot/internal/prompts"
	"shutterseek-qqbot/internal/state"
)

var cstZone = time.FixedZone("CST", 8*3600)

// ChatRequest encapsulates one conversational turn for PhotoAgent.
type ChatRequest struct {
	ConvKey      string
	Scope        string
	UserMessage  string
	History      []state.Turn
	SeenPhotoIDs []int64
	OnProgress   func(stage string)
}

const guardFallbackReply = "刚才找图时出了点小岔子，照片没能正常发出去。麻烦再发一次你想找的画面，照片姬重新帮你搜～"

// ChatResponse returns the LLM reply text and queued original photo IDs.
type ChatResponse struct {
	Reply       string
	PhotoIDs    []int64
	SkipHistory bool
}

type agentOptions struct {
	thumbs    ThumbnailFetcher
	traceSink TraceSink
	prompts   *prompts.Loader
}

// PhotoAgentOption configures optional PhotoAgent capabilities such as multimodal inspection.
type PhotoAgentOption func(*agentOptions)

// WithThumbnailFetcher enables the multimodal inspect_photos tool backed by thumbs.
func WithThumbnailFetcher(thumbs ThumbnailFetcher) PhotoAgentOption {
	return func(o *agentOptions) {
		o.thumbs = thumbs
	}
}

// WithTraceSink persists completed structured agent traces for admin inspection.
func WithTraceSink(sink TraceSink) PhotoAgentOption {
	return func(o *agentOptions) {
		o.traceSink = sink
	}
}

// WithPrompts attaches a hot-reloading prompts loader for customizable instructions.
func WithPrompts(loader *prompts.Loader) PhotoAgentOption {
	return func(o *agentOptions) {
		o.prompts = loader
	}
}

// PhotoAgent orchestrates ShutterSeek MCP retrieval and photo delivery using CloudWeGo Eino ReAct.
type PhotoAgent struct {
	reactAgent *react.Agent
	maxPhotos  int
	timeout    time.Duration
	hasVision  bool
	traceSink  TraceSink
	prompts    *prompts.Loader
	nowFunc    func() time.Time
	logf       func(format string, args ...any)
}

// NewOpenAIChatModel constructs an OpenAI-compatible Eino tool-calling model.
func NewOpenAIChatModel(ctx context.Context, cfg *config.Config) (model.ToolCallingChatModel, error) {
	return openai.NewChatModel(ctx, &openai.ChatModelConfig{
		BaseURL: cfg.LLMBaseURL,
		APIKey:  cfg.LLMAPIKey,
		Model:   cfg.LLMModel,
		Timeout: cfg.LLMTimeout,
	})
}

// NewPhotoAgent constructs a ReAct agent combining remote MCP tools, optional vision inspection, and deliver_photos.
func NewPhotoAgent(
	ctx context.Context,
	chatModel model.ToolCallingChatModel,
	mcpTools []tool.BaseTool,
	maxPhotos, maxSteps int,
	timeout time.Duration,
	opts ...PhotoAgentOption,
) (*PhotoAgent, error) {
	if maxPhotos <= 0 {
		maxPhotos = 6
	}
	if maxSteps <= 0 {
		maxSteps = 16
	}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}

	var cfg agentOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	allTools := make([]tool.BaseTool, 0, len(mcpTools)+2)
	allTools = append(allTools, mcpTools...)
	hasVision := false
	if cfg.thumbs != nil && chatModel != nil {
		allTools = append(allTools, &inspectTool{
			chatModel:  chatModel,
			thumbs:     cfg.thumbs,
			prompts:    cfg.prompts,
			maxInspect: defaultInspectLimit,
			maxEdge:    defaultInspectMaxEdge,
		})
		hasVision = true
	}
	allTools = append(allTools, &deliverTool{maxPhotos: maxPhotos})

	ra, err := react.NewAgent(ctx, &react.AgentConfig{
		ToolCallingModel: chatModel,
		ToolsConfig: compose.ToolsNodeConfig{
			Tools: allTools,
		},
		MaxStep: maxSteps,
	})
	if err != nil {
		return nil, fmt.Errorf("create eino react agent: %w", err)
	}

	return &PhotoAgent{
		reactAgent: ra,
		maxPhotos:  maxPhotos,
		timeout:    timeout,
		hasVision:  hasVision,
		traceSink:  cfg.traceSink,
		prompts:    cfg.prompts,
		nowFunc:    time.Now,
		logf:       log.Printf,
	}, nil
}

// Chat runs one conversational turn and returns reply text plus queued photo IDs.
func (a *PhotoAgent) Chat(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	reqCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline && a.timeout > 0 {
		reqCtx, cancel = context.WithTimeout(ctx, a.timeout)
		defer cancel()
	}

	scope := mcpbridge.ScopePublic
	if req.Scope == mcpbridge.ScopeAdmin {
		scope = mcpbridge.ScopeAdmin
	}
	reqCtx = mcpbridge.WithScope(reqCtx, scope)

	collector := NewDeliveryCollector(a.maxPhotos)
	reqCtx = WithCollector(reqCtx, collector)

	msgs := []*schema.Message{
		schema.SystemMessage(a.buildSystemPrompt(scope, req.SeenPhotoIDs)),
		schema.UserMessage(formatUserPromptWithHistory(req.History, req.UserMessage)),
	}

	tracer := newTurnTracer(req.ConvKey, scope, a.logf)
	tracer.onProgress = req.OnProgress
	tracer.sink = a.traceSink
	tracer.prompts = a.prompts
	tracer.logStart(len(req.History), len(req.SeenPhotoIDs), req.UserMessage)

	outMsg, err := a.reactAgent.Generate(
		reqCtx,
		msgs,
		flowagent.WithComposeOptions(compose.WithCallbacks(tracer.handler())),
	)
	if err != nil {
		tracer.logDone(nil, "", err)
		return ChatResponse{}, err
	}

	var reply string
	if outMsg != nil {
		reply = stripMarkdown(outMsg.Content)
	}
	ids := collector.PhotoIDs()
	skipHistory := false
	if len(ids) == 0 && looksLikeUndeliveredPhotoReply(reply) {
		tracer.logf("[agent %s] guard triggered: reply claimed photos without deliver_photos, retrying", tracer.id)
		retryMsgs := make([]*schema.Message, 0, len(msgs)+2)
		retryMsgs = append(retryMsgs, msgs...)
		retryMsgs = append(retryMsgs,
			schema.AssistantMessage(reply, nil),
			schema.UserMessage("系统校验提醒：你刚才的回复声称已经挑选或发送了照片，但你并未调用 deliver_photos，实际发出照片数量为 0，用户看不到任何图片。如果你要给用户发照片，请立即调用 search_photos/list_albums 等工具检索，并调用 deliver_photos(photo_ids=[...]) 实际发出照片后再回复；如果确实找不到或需要婉拒，请如实说明，不要编造照片描述。"),
		)
		retryOut, retryErr := a.reactAgent.Generate(
			reqCtx,
			retryMsgs,
			flowagent.WithComposeOptions(compose.WithCallbacks(tracer.handler())),
		)
		if retryErr == nil && retryOut != nil {
			reply = stripMarkdown(retryOut.Content)
		}
		ids = collector.PhotoIDs()
		if len(ids) == 0 && (retryErr != nil || looksLikeUndeliveredPhotoReply(reply)) {
			tracer.logf("[agent %s] guard fallback: still no delivered photos after retry (err=%v)", tracer.id, retryErr)
			reply = guardFallbackReply
			skipHistory = true
		}
	}
	if reply == "" && len(ids) > 0 {
		reply = fmt.Sprintf("找到 %d 张相关照片，这就发给你。", len(ids))
	}
	tracer.logDone(ids, reply, nil)
	return ChatResponse{
		Reply:       reply,
		PhotoIDs:    ids,
		SkipHistory: skipHistory,
	}, nil
}

func formatUserPromptWithHistory(history []state.Turn, currentMsg string) string {
	turns := make([]state.Turn, 0, len(history))
	for _, t := range history {
		if strings.TrimSpace(t.User) != "" || strings.TrimSpace(t.Assistant) != "" {
			turns = append(turns, t)
		}
	}
	if len(turns) == 0 {
		return currentMsg
	}

	var b strings.Builder
	b.WriteString("以下是本会话近期对话记录（仅用于理解“换一批/再看看”等指代上下文；每轮新的找图请求都必须重新调用工具检索并调用 deliver_photos 发图，严禁直接模仿历史回复编造照片）：\n")
	for _, t := range turns {
		if u := strings.TrimSpace(t.User); u != "" {
			b.WriteString(fmt.Sprintf("- 用户：%s\n", u))
		}
		if a := strings.TrimSpace(t.Assistant); a != "" {
			if t.PhotoCount > 0 {
				b.WriteString(fmt.Sprintf("  照片姬（实发%d张）：%s\n", t.PhotoCount, a))
			} else {
				b.WriteString(fmt.Sprintf("  照片姬：%s\n", a))
			}
		}
	}
	b.WriteString("---\n当前用户消息：\n")
	b.WriteString(currentMsg)
	return b.String()
}

func (a *PhotoAgent) currentPrompts() prompts.Config {
	if a.prompts != nil {
		return a.prompts.Current()
	}
	return prompts.DefaultConfig()
}

func (a *PhotoAgent) buildSystemPrompt(scope string, seenIDs []int64) string {
	p := a.currentPrompts()
	now := a.nowFunc().In(cstZone)
	scopeDesc := "public（群聊/访客范围，仅限公开相册照片；后端 SQL 已强制隔离私密照片）"
	if scope == mcpbridge.ScopeAdmin {
		scopeDesc = "admin（仅限主人私聊，可检索全库照片与相册）"
	}

	var b strings.Builder
	if p.SystemPromptOverride != "" {
		rendered := strings.NewReplacer(
			"{{DATE}}", now.Format("2006-01-02"),
			"{{YEAR}}", strconv.Itoa(now.Year()),
			"{{SCOPE_DESC}}", scopeDesc,
			"{{MAX_PHOTOS}}", strconv.Itoa(a.maxPhotos),
		).Replace(p.SystemPromptOverride)
		b.WriteString(rendered)
		if !strings.HasSuffix(rendered, "\n") {
			b.WriteByte('\n')
		}
	} else {
		b.WriteString(p.Persona)
		b.WriteByte('\n')
		b.WriteString(fmt.Sprintf("当前日期（+08 东八区）：%s（今年是 %d 年）。\n", now.Format("2006-01-02"), now.Year()))
		b.WriteString(fmt.Sprintf("当前可见权限：%s。\n", scopeDesc))
		b.WriteString(fmt.Sprintf("单次最多发送 %d 张照片；若用户明确指定了数量（如“一张”“三张”），必须严格按指定数量返回（不超过上限）；未指定时优先挑最契合的 1-4 张。\n\n", a.maxPhotos))

		b.WriteString("职责边界：\n")
		b.WriteString(p.ScopeRules)
		b.WriteString("\n\n")

		b.WriteString("工具使用规范：\n")
		b.WriteString(fmt.Sprintf("1. 需要按事件、地点或相册名找图（如“%s”）或不确定有哪些相册时，先调用 list_albums 查看相册标题和起止日期，结合 album_id 检索。\n", p.AlbumExamples))
		b.WriteString("2. 不确定库内有哪些年份/月份的照片时，可调用 get_date_distribution 查看可见时间分布。\n")
		b.WriteString(fmt.Sprintf("3. 调用 search_photos 搜索：视觉画面词（如“%s”）放进 query，日期范围转成 +08 YYYY-MM 或 YYYY-MM-DD 传入 from/to；纯看近期照片用 sort=recent，随便看看用 sort=random。\n", p.VisualExamples))
		b.WriteString("4. 若返回 scope_total=0 且有 visible_date_min/visible_date_max，说明所选时间/相册在当前权限下没有照片：先尝试放宽条件重搜，或坦诚告知用户当前可见照片的时间范围。\n")
		nextRule := 5
		if a.hasVision {
			b.WriteString("5. 多模态识图复核：当用户对具体画面内容、清晰度、构图、人物状态或特定场景有要求，或检索结果相似度接近需要精选时，请调用 inspect_photos(photo_ids=[...], criteria=...) 查看 3-6 张候选缩略图的实际画面，剔除跑题/模糊/闭眼等照片后再挑出最佳结果；若是纯机械需求（如“最近 3 张”“随便来几张”）可直接发图，无需额外识图。\n")
			nextRule = 6
		}
		b.WriteString(fmt.Sprintf("%d. 决定要发出哪些照片后，必须先调用 deliver_photos(photo_ids=[...], caption=...)，再输出简短自然的中文回复；绝不要把 /api/v1/bot/... 等内部链接或 JSON 原样贴给用户，也不要编造未查到的照片。严禁在未调用工具或未调用 deliver_photos 的情况下声称已经翻找、挑选或发送了照片。\n", nextRule))
		b.WriteString(fmt.Sprintf("%d. 回复格式与事实约束：QQ 客户端不支持渲染 Markdown，严禁使用 **加粗**、*斜体*、`代码`、# 标题、- 列表或 [文本](链接) 等任何 Markdown 语法，只输出纯文本；可以简洁客观地描述你通过识图亲眼看到的画面特征，但对于未经识图查看的照片绝不要编造画面细节。\n", nextRule+1))

		if p.ExtraInstructions != "" {
			b.WriteString("\n补充要求：\n")
			b.WriteString(p.ExtraInstructions)
			b.WriteByte('\n')
		}
	}

	if len(seenIDs) > 0 {
		limit := len(seenIDs)
		if limit > 50 {
			limit = 50
		}
		strs := make([]string, limit)
		for i := 0; i < limit; i++ {
			strs[i] = fmt.Sprintf("%d", seenIDs[i])
		}
		b.WriteString(fmt.Sprintf("\n本会话近期已发过的 photo_id：[%s]。当用户说“换一批/再来几张/不要这几张”时，请把这些 ID 放进 search_photos 的 exclude_ids。", strings.Join(strs, ", ")))
	}
	return b.String()
}
