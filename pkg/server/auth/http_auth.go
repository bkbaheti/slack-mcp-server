package auth

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"go.uber.org/zap"
)

// RequireAPIKey wraps an HTTP handler (the SSE or streamable HTTP MCP server)
// so that every request must carry "Authorization: Bearer <key>" when an API
// key is configured (SLACK_MCP_API_KEY, or the deprecated
// SLACK_MCP_SSE_API_KEY). A request without a matching key gets 401 with
// "WWW-Authenticate: Bearer" before the MCP layer sees it, which closes
// requests such as tools/list that never reach the tool middleware.
//
// The key is read on each request. With no key configured every request is
// passed through, as before.
func RequireAPIKey(next http.Handler, logger *zap.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, _ := configuredAPIKey()
		if key == "" {
			next.ServeHTTP(w, r)
			return
		}

		if subtle.ConstantTimeCompare([]byte(key), []byte(bearerToken(r.Header.Get("Authorization")))) != 1 {
			logger.Warn("Rejected HTTP request without a valid API key",
				zap.String("context", "http"),
				zap.String("method", r.Method),
				zap.String("path", r.URL.Path),
			)
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// bearerToken extracts the key from an Authorization header value. The scheme
// "Bearer" is matched case-insensitively (RFC 7235); a bare key with no scheme
// is accepted too, as the tool middleware always did.
func bearerToken(header string) string {
	if len(header) > 7 && strings.EqualFold(header[:7], "Bearer ") {
		return header[7:]
	}
	return header
}
