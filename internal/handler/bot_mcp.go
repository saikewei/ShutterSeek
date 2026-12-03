package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"shutterseek/internal/middleware"
	"shutterseek/internal/service"
)

type mcpSearchPhotosInput struct {
	Query         string  `json:"query,omitempty" jsonschema:"Semantic visual search text (optional when from/to, album_id(s), or sort is specified)"`
	From          string  `json:"from,omitempty" jsonschema:"Inclusive start date in +08 time (YYYY-MM, YYYY-MM-DD, or RFC3339)"`
	To            string  `json:"to,omitempty" jsonschema:"Inclusive end date or month in +08 time (YYYY-MM, YYYY-MM-DD, or RFC3339)"`
	AlbumID       int64   `json:"album_id,omitempty" jsonschema:"Filter by a single album ID"`
	AlbumIDs      []int64 `json:"album_ids,omitempty" jsonschema:"Filter by multiple album IDs"`
	ExcludeIDs    []int64 `json:"exclude_ids,omitempty" jsonschema:"Photo IDs to exclude for pagination"`
	Sort          string  `json:"sort,omitempty" jsonschema:"Sort mode: relevance (default with query), sample (default without query), recent, or random"`
	Limit         int     `json:"limit,omitempty" jsonschema:"Maximum photos to return (default 20, max 60)"`
	MinScore      float64 `json:"min_score,omitempty" jsonschema:"Optional minimum cosine similarity score threshold (0..1)"`
	Diversify     *bool   `json:"diversify,omitempty" jsonschema:"Enable burst deduplication and MMR diversity reranking (default true)"`
	IncludeAlbums bool    `json:"include_albums,omitempty" jsonschema:"Attach visible album memberships for each returned photo"`
}

type mcpGetPhotoInput struct {
	PhotoID int64 `json:"photo_id" jsonschema:"Numeric photo ID"`
}

type mcpListAlbumsOutput struct {
	Scope string                 `json:"scope"`
	Total int                    `json:"total"`
	Items []service.BotAlbumItem `json:"items"`
}

type mcpGetDatesInput struct {
	AlbumID     int64  `json:"album_id,omitempty" jsonschema:"Optional album ID to scope timeline counts"`
	Granularity string `json:"granularity,omitempty" jsonschema:"Aggregation granularity: month (default) or day"`
}

func boolPtr(v bool) *bool { return &v }

// NewBotMCPHandler builds a stateless Streamable HTTP MCP server backed by BotService.
// Tool outputs return metadata plus original_url/thumbnail_url paths so callers can fetch
// full-resolution images directly over HTTP instead of embedding large base64 blobs.
func NewBotMCPHandler(botSvc *service.BotService) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{
		Name:    "shutterseek",
		Version: "1.0.0",
	}, nil)

	readOnlyAnn := &mcp.ToolAnnotations{
		ReadOnlyHint:    true,
		IdempotentHint:  true,
		DestructiveHint: boolPtr(false),
		OpenWorldHint:   boolPtr(false),
	}

	mcp.AddTool(server, &mcp.Tool{
		Name:        "search_photos",
		Description: "Search or sample photos by visual query, +08 date range, album_id(s), or sort order. Returns structured metadata plus authenticated original_url and thumbnail_url paths (no base64 image blobs) for separate HTTP download.",
		Annotations: readOnlyAnn,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpSearchPhotosInput) (*mcp.CallToolResult, *service.BotQueryResponse, error) {
		if botSvc == nil {
			return nil, nil, service.ErrBotUnavailable
		}
		auth, ok := middleware.BotAuthFromContext(ctx)
		if !ok {
			return nil, nil, errors.New("unauthorized bot context")
		}
		res, err := botSvc.QueryPhotos(ctx, auth.Role, auth.Scope, service.BotQueryRequest{
			Query:         in.Query,
			From:          in.From,
			To:            in.To,
			AlbumID:       in.AlbumID,
			AlbumIDs:      in.AlbumIDs,
			ExcludeIDs:    in.ExcludeIDs,
			Sort:          in.Sort,
			Limit:         in.Limit,
			MinScore:      in.MinScore,
			Diversify:     in.Diversify,
			IncludeAlbums: in.IncludeAlbums,
		})
		if err != nil {
			return nil, nil, err
		}
		return nil, res, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_photo",
		Description: "Get EXIF details, visible album memberships, and original_url/thumbnail_url download paths for a single photo ID.",
		Annotations: readOnlyAnn,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpGetPhotoInput) (*mcp.CallToolResult, *service.BotPhotoItem, error) {
		if botSvc == nil {
			return nil, nil, service.ErrBotUnavailable
		}
		auth, ok := middleware.BotAuthFromContext(ctx)
		if !ok {
			return nil, nil, errors.New("unauthorized bot context")
		}
		item, err := botSvc.GetPhoto(ctx, auth.Role, in.PhotoID)
		if err != nil {
			return nil, nil, err
		}
		return nil, item, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_albums",
		Description: "List visible albums with titles, descriptions, photo counts, and date_min/date_max coverage.",
		Annotations: readOnlyAnn,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, mcpListAlbumsOutput, error) {
		if botSvc == nil {
			return nil, mcpListAlbumsOutput{}, service.ErrBotUnavailable
		}
		auth, ok := middleware.BotAuthFromContext(ctx)
		if !ok {
			return nil, mcpListAlbumsOutput{}, errors.New("unauthorized bot context")
		}
		items, err := botSvc.ListAlbums(ctx, auth.Role)
		if err != nil {
			return nil, mcpListAlbumsOutput{}, err
		}
		return nil, mcpListAlbumsOutput{
			Scope: auth.Scope,
			Total: len(items),
			Items: items,
		}, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_date_distribution",
		Description: "Get monthly (default) or daily photo counts and visible date_min/date_max bounds, optionally scoped to an album_id.",
		Annotations: readOnlyAnn,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpGetDatesInput) (*mcp.CallToolResult, *service.BotDatesResponse, error) {
		if botSvc == nil {
			return nil, nil, service.ErrBotUnavailable
		}
		auth, ok := middleware.BotAuthFromContext(ctx)
		if !ok {
			return nil, nil, errors.New("unauthorized bot context")
		}
		res, err := botSvc.GetDates(ctx, auth.Role, auth.Scope, in.AlbumID, in.Granularity)
		if err != nil {
			return nil, nil, err
		}
		return nil, res, nil
	})

	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return server
	}, &mcp.StreamableHTTPOptions{
		Stateless:                    true,
		JSONResponse:                 true,
		DisableLocalhostProtection:   true,
		PropagateRequestCancellation: true,
	})
}

// BotMCPHandler returns a Gin handler exposing the read-only MCP Streamable HTTP endpoint.
func (h *Handler) BotMCPHandler() gin.HandlerFunc {
	return gin.WrapH(NewBotMCPHandler(h.BotSvc))
}
