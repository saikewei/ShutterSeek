package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/cloudwego/eino/components/tool"

	"shutterseek-qqbot/internal/agent"
	"shutterseek-qqbot/internal/config"
	"shutterseek-qqbot/internal/mcpbridge"
	"shutterseek-qqbot/internal/media"
	"shutterseek-qqbot/internal/onebot"
	"shutterseek-qqbot/internal/prompts"
	"shutterseek-qqbot/internal/server"
	"shutterseek-qqbot/internal/state"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	rootCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	rdb := state.NewRedisClient(cfg.RedisHost, cfg.RedisPort, cfg.RedisPassword, cfg.RedisDB)
	if rdb != nil {
		pingCtx, cancel := context.WithTimeout(rootCtx, 2*time.Second)
		if err := rdb.Ping(pingCtx).Err(); err != nil {
			log.Printf("⚠ Redis unavailable (%v), falling back to in-memory store", err)
			_ = rdb.Close()
			rdb = nil
		} else {
			defer rdb.Close()
			log.Printf("✓ Redis connected (%s:%d db=%d)", cfg.RedisHost, cfg.RedisPort, cfg.RedisDB)
		}
		cancel()
	} else {
		log.Printf("ℹ Redis host unset; using in-memory conversation store")
	}
	store := state.NewStore(rdb)

	bridge := mcpbridge.NewBridge(cfg.ShutterSeekURL, cfg.PublicToken, cfg.AdminToken)
	defer bridge.Close()

	mcpTools, err := discoverMCPWithRetry(rootCtx, bridge)
	if err != nil {
		log.Fatalf("discover MCP tools: %v", err)
	}
	log.Printf("✓ MCP connected (%s), discovered %d tools (admin_scope=%t)", cfg.ShutterSeekURL, len(mcpTools), cfg.AdminToken != "")

	chatModel, err := agent.NewOpenAIChatModel(rootCtx, cfg)
	if err != nil {
		log.Fatalf("init LLM client: %v", err)
	}
	log.Printf("✓ LLM ready (model=%s)", cfg.LLMModel)

	promptLoader := prompts.NewLoader(cfg.PromptsFile)

	relay := media.NewRelay(cfg.ShutterSeekURL, cfg.PublicToken, cfg.AdminToken, cfg.MediaBaseURL, cfg.MediaTTL)
	photoAgent, err := agent.NewPhotoAgent(
		rootCtx,
		chatModel,
		mcpTools,
		cfg.MaxPhotosPerReply,
		cfg.MaxSteps,
		cfg.LLMTimeout,
		agent.WithThumbnailFetcher(relay),
		agent.WithTraceSink(store),
		agent.WithPrompts(promptLoader),
	)
	if err != nil {
		log.Fatalf("init Eino ReAct agent: %v", err)
	}

	obServer := onebot.NewServer(cfg, photoAgent, store, relay)
	obServer.SetPrompts(promptLoader)
	mux := server.NewMux(cfg, photoAgent, store, relay, obServer)

	httpSrv := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("🚀 qqbot listening on :%d (onebot=%t, debug=%t, groups=%d, media=%s)",
			cfg.Port, cfg.OneBotToken != "", cfg.DebugToken != "", len(cfg.AllowedGroups), cfg.MediaMode)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server: %v", err)
		}
	}()

	<-rootCtx.Done()
	log.Println("Shutting down qqbot...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown error: %v", err)
	}
}

func discoverMCPWithRetry(ctx context.Context, bridge *mcpbridge.Bridge) ([]tool.BaseTool, error) {
	var lastErr error
	for attempt := 1; attempt <= 10; attempt++ {
		tryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		tools, err := bridge.DiscoverTools(tryCtx)
		cancel()
		if err == nil {
			return tools, nil
		}
		lastErr = err
		log.Printf("⏳ Waiting for ShutterSeek MCP (%d/10): %v", attempt, err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	return nil, lastErr
}
