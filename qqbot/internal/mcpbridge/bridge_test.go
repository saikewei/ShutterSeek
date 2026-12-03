package mcpbridge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/tool"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type scopeInput struct {
	Query string `json:"query" jsonschema:"search keyword"`
}

type scopeOutput struct {
	Scope string `json:"scope"`
	Query string `json:"query"`
}

func TestBridge_DiscoverAndRouteScope(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "mock-shutterseek", Version: "1.0.0"}, nil)
	type ctxKey struct{}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "search_photos",
		Description: "Mock photo search",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in scopeInput) (*mcp.CallToolResult, scopeOutput, error) {
		scope, _ := ctx.Value(ctxKey{}).(string)
		return nil, scopeOutput{Scope: scope, Query: in.Query}, nil
	})

	mcpHTTP := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return srv
	}, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/bot/mcp", func(w http.ResponseWriter, r *http.Request) {
		var scope string
		switch r.Header.Get("Authorization") {
		case "Bearer pub-secret":
			scope = ScopePublic
		case "Bearer adm-secret":
			scope = ScopeAdmin
		default:
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, scope))
		mcpHTTP.ServeHTTP(w, r)
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	bridge := NewBridge(ts.URL, "pub-secret", "adm-secret")
	defer bridge.Close()

	tools, err := bridge.DiscoverTools(context.Background())
	if err != nil {
		t.Fatalf("DiscoverTools: %v", err)
	}
	if len(tools) != 1 {
		t.Fatalf("tools len = %d, want 1", len(tools))
	}

	inv := tools[0].(tool.InvokableTool)
	info, err := inv.Info(context.Background())
	if err != nil || info.Name != "search_photos" || info.ParamsOneOf == nil {
		t.Fatalf("unexpected tool info: %+v err=%v", info, err)
	}
	if _, err := info.ParamsOneOf.ToJSONSchema(); err != nil {
		t.Fatalf("ToJSONSchema failed: %v", err)
	}

	// Default context uses public token.
	pubOut, err := inv.InvokableRun(context.Background(), `{"query":"sea"}`)
	if err != nil || !strings.Contains(pubOut, `"scope":"public"`) {
		t.Fatalf("public call = (%q, %v)", pubOut, err)
	}

	// Admin context routes through admin bearer token.
	admCtx := WithScope(context.Background(), ScopeAdmin)
	admOut, err := inv.InvokableRun(admCtx, `{"query":"private"}`)
	if err != nil || !strings.Contains(admOut, `"scope":"admin"`) {
		t.Fatalf("admin call = (%q, %v)", admOut, err)
	}

	// Without an admin token configured, ScopeAdmin fails closed to public.
	pubOnlyBridge := NewBridge(ts.URL, "pub-secret", "")
	defer pubOnlyBridge.Close()
	pubTools, err := pubOnlyBridge.DiscoverTools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	fallbackOut, err := pubTools[0].(tool.InvokableTool).InvokableRun(WithScope(context.Background(), ScopeAdmin), `{"query":"x"}`)
	if err != nil || !strings.Contains(fallbackOut, `"scope":"public"`) {
		t.Fatalf("expected fail-closed public scope, got (%q, %v)", fallbackOut, err)
	}
}
