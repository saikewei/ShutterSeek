package middleware

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"shutterseek/internal/config"
)

// BotAuth describes the verified caller role and visibility scope for bot routes.
type BotAuth struct {
	Role  string // "guest" or "admin"
	Scope string // "public" or "admin"
}

type botAuthContextKey struct{}

// WithBotAuth returns a copy of ctx carrying the verified BotAuth.
func WithBotAuth(ctx context.Context, auth BotAuth) context.Context {
	return context.WithValue(ctx, botAuthContextKey{}, auth)
}

// BotAuthFromContext extracts the verified BotAuth injected by BotAuthRequired.
func BotAuthFromContext(ctx context.Context) (BotAuth, bool) {
	if ctx == nil {
		return BotAuth{}, false
	}
	auth, ok := ctx.Value(botAuthContextKey{}).(BotAuth)
	if !ok || auth.Role == "" || auth.Scope == "" {
		return BotAuth{}, false
	}
	return auth, true
}

// BotAuthRequired validates static bearer tokens for bot REST and MCP endpoints.
// It fails closed with 404 when no bot tokens are configured.
func BotAuthRequired(cfg config.BotConfig) gin.HandlerFunc {
	publicTok := strings.TrimSpace(cfg.PublicToken)
	adminTok := strings.TrimSpace(cfg.AdminToken)

	return func(c *gin.Context) {
		if publicTok == "" && adminTok == "" {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "bot api disabled"})
			return
		}

		raw := strings.TrimSpace(c.GetHeader("Authorization"))
		if len(raw) <= len("Bearer ") || !strings.EqualFold(raw[:7], "Bearer ") {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
			return
		}
		token := strings.TrimSpace(raw[7:])
		if token == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
			return
		}

		// Compare the lowest-privilege token first so accidentally configuring
		// identical public and admin tokens resolves safely to guest/public.
		var auth BotAuth
		switch {
		case publicTok != "" && subtle.ConstantTimeCompare([]byte(token), []byte(publicTok)) == 1:
			auth = BotAuth{Role: "guest", Scope: "public"}
		case adminTok != "" && subtle.ConstantTimeCompare([]byte(token), []byte(adminTok)) == 1:
			auth = BotAuth{Role: "admin", Scope: "admin"}
		default:
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
			return
		}

		c.Set("role", auth.Role)
		c.Set("bot_scope", auth.Scope)
		c.Request = c.Request.WithContext(WithBotAuth(c.Request.Context(), auth))
		c.Next()
	}
}
