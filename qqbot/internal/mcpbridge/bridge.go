package mcpbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	einojsonschema "github.com/eino-contrib/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// ScopePublic restricts bot queries to public albums via SHUTTERSEEK_BOT_PUBLIC_TOKEN.
	ScopePublic = "public"
	// ScopeAdmin unlocks full-library read access via SHUTTERSEEK_BOT_ADMIN_TOKEN.
	ScopeAdmin = "admin"
)

type scopeContextKey struct{}

// WithScope binds the visibility scope (ScopePublic or ScopeAdmin) to ctx.
func WithScope(ctx context.Context, scope string) context.Context {
	if scope != ScopeAdmin {
		scope = ScopePublic
	}
	return context.WithValue(ctx, scopeContextKey{}, scope)
}

// ScopeFromContext extracts the visibility scope from ctx (defaults to ScopePublic).
func ScopeFromContext(ctx context.Context) string {
	if ctx == nil {
		return ScopePublic
	}
	if s, ok := ctx.Value(scopeContextKey{}).(string); ok && s == ScopeAdmin {
		return ScopeAdmin
	}
	return ScopePublic
}

type bearerRoundTripper struct {
	token string
	base  http.RoundTripper
}

func (b bearerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	if b.token != "" {
		clone.Header.Set("Authorization", "Bearer "+b.token)
	}
	rt := b.base
	if rt == nil {
		rt = http.DefaultTransport
	}
	return rt.RoundTrip(clone)
}

// Bridge connects to ShutterSeek's Streamable HTTP MCP endpoint and adapts discovered
// MCP tools into Eino InvokableTool instances with per-request scope routing.
type Bridge struct {
	endpoint    string
	publicToken string
	adminToken  string
	httpTimeout time.Duration

	mu       sync.Mutex
	sessions map[string]*mcp.ClientSession
}

// NewBridge creates a Bridge targeting ShutterSeek's /api/v1/bot/mcp endpoint.
func NewBridge(shutterSeekURL, publicToken, adminToken string) *Bridge {
	endpoint := strings.TrimRight(shutterSeekURL, "/")
	if !strings.HasSuffix(endpoint, "/api/v1/bot/mcp") {
		endpoint += "/api/v1/bot/mcp"
	}
	return &Bridge{
		endpoint:    endpoint,
		publicToken: strings.TrimSpace(publicToken),
		adminToken:  strings.TrimSpace(adminToken),
		httpTimeout: 30 * time.Second,
		sessions:    make(map[string]*mcp.ClientSession),
	}
}

// Close closes any active MCP client sessions.
func (b *Bridge) Close() {
	b.mu.Lock()
	sessions := b.sessions
	b.sessions = make(map[string]*mcp.ClientSession)
	b.mu.Unlock()
	for _, s := range sessions {
		if s != nil {
			_ = s.Close()
		}
	}
}

// DiscoverTools queries tools/list from ShutterSeek and wraps each tool for Eino.
func (b *Bridge) DiscoverTools(ctx context.Context) ([]tool.BaseTool, error) {
	sess, err := b.session(ctx, ScopePublic)
	if err != nil {
		return nil, err
	}
	res, err := sess.ListTools(ctx, nil)
	if err != nil {
		b.dropSession(ScopePublic, sess)
		sess, err = b.session(ctx, ScopePublic)
		if err != nil {
			return nil, err
		}
		res, err = sess.ListTools(ctx, nil)
		if err != nil {
			return nil, fmt.Errorf("mcp list tools: %w", err)
		}
	}

	tools := make([]tool.BaseTool, 0, len(res.Tools))
	for _, t := range res.Tools {
		tools = append(tools, &mcpEinoTool{
			bridge: b,
			info:   toEinoToolInfo(t),
			name:   t.Name,
		})
	}
	return tools, nil
}

func (b *Bridge) effectiveScope(requested string) (scope string, token string) {
	if requested == ScopeAdmin && b.adminToken != "" {
		return ScopeAdmin, b.adminToken
	}
	return ScopePublic, b.publicToken
}

func (b *Bridge) session(ctx context.Context, requestedScope string) (*mcp.ClientSession, error) {
	scope, tok := b.effectiveScope(requestedScope)
	if tok == "" {
		return nil, fmt.Errorf("no MCP bearer token configured for scope %s", scope)
	}

	b.mu.Lock()
	if s := b.sessions[scope]; s != nil {
		b.mu.Unlock()
		return s, nil
	}
	b.mu.Unlock()

	client := mcp.NewClient(&mcp.Implementation{
		Name:    "shutterseek-qqbot",
		Version: "1.0.0",
	}, nil)
	transport := &mcp.StreamableClientTransport{
		Endpoint:             b.endpoint,
		DisableStandaloneSSE: true,
		HTTPClient: &http.Client{
			Timeout:   b.httpTimeout,
			Transport: bearerRoundTripper{token: tok},
		},
	}
	sess, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, fmt.Errorf("connect mcp (%s): %w", scope, err)
	}

	b.mu.Lock()
	if existing := b.sessions[scope]; existing != nil {
		b.mu.Unlock()
		_ = sess.Close()
		return existing, nil
	}
	b.sessions[scope] = sess
	b.mu.Unlock()
	return sess, nil
}

func (b *Bridge) dropSession(scope string, expected *mcp.ClientSession) {
	b.mu.Lock()
	cur := b.sessions[scope]
	if cur != nil && (expected == nil || cur == expected) {
		delete(b.sessions, scope)
	} else {
		cur = nil
	}
	b.mu.Unlock()
	if cur != nil {
		_ = cur.Close()
	}
}

func (b *Bridge) callTool(ctx context.Context, name string, args map[string]any) (*mcp.CallToolResult, error) {
	scope, _ := b.effectiveScope(ScopeFromContext(ctx))
	sess, err := b.session(ctx, scope)
	if err != nil {
		return nil, err
	}
	params := &mcp.CallToolParams{
		Name:      name,
		Arguments: args,
	}
	res, err := sess.CallTool(ctx, params)
	if err != nil {
		b.dropSession(scope, sess)
		sess2, err2 := b.session(ctx, scope)
		if err2 != nil {
			return nil, err
		}
		res, err = sess2.CallTool(ctx, params)
		if err != nil {
			return nil, err
		}
	}
	return res, nil
}

type mcpEinoTool struct {
	bridge *Bridge
	name   string
	info   *schema.ToolInfo
}

func (t *mcpEinoTool) Info(context.Context) (*schema.ToolInfo, error) {
	return t.info, nil
}

func (t *mcpEinoTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...tool.Option) (string, error) {
	args := map[string]any{}
	if trimmed := strings.TrimSpace(argumentsInJSON); trimmed != "" && trimmed != "null" {
		if err := json.Unmarshal([]byte(trimmed), &args); err != nil {
			return fmt.Sprintf(`{"error":"invalid JSON arguments: %s"}`, err.Error()), nil
		}
	}

	res, err := t.bridge.callTool(ctx, t.name, args)
	if err != nil {
		return "", err
	}
	return formatCallToolResult(res), nil
}

func toEinoToolInfo(mt *mcp.Tool) *schema.ToolInfo {
	var js einojsonschema.Schema
	if mt.InputSchema != nil {
		if raw, err := json.Marshal(mt.InputSchema); err == nil {
			_ = json.Unmarshal(raw, &js)
		}
	}
	if js.Type == "" {
		js.Type = "object"
	}
	return &schema.ToolInfo{
		Name:        mt.Name,
		Desc:        mt.Description,
		ParamsOneOf: schema.NewParamsOneOfByJSONSchema(&js),
	}
}

func formatCallToolResult(res *mcp.CallToolResult) string {
	if res == nil {
		return "{}"
	}
	if res.IsError {
		msg := extractContentText(res.Content)
		if msg == "" {
			msg = "tool call failed"
		}
		b, _ := json.Marshal(map[string]string{"error": msg})
		return string(b)
	}
	if res.StructuredContent != nil {
		if b, err := json.Marshal(res.StructuredContent); err == nil {
			return string(b)
		}
	}
	if txt := extractContentText(res.Content); txt != "" {
		return txt
	}
	return "{}"
}

func extractContentText(contents []mcp.Content) string {
	if len(contents) == 0 {
		return ""
	}
	var parts []string
	for _, c := range contents {
		if tc, ok := c.(*mcp.TextContent); ok && tc.Text != "" {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}
