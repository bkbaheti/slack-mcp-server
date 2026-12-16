package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"
)

func TestUnitRequireAPIKey(t *testing.T) {
	tests := []struct {
		name       string
		key        string
		deprecated string
		header     string
		wantStatus int
	}{
		{name: "no key configured, no header", wantStatus: http.StatusOK},
		{name: "no key configured, any header", header: "Bearer whatever", wantStatus: http.StatusOK},
		{name: "key set, no header", key: "secret", wantStatus: http.StatusUnauthorized},
		{name: "key set, wrong key", key: "secret", header: "Bearer nope", wantStatus: http.StatusUnauthorized},
		{name: "key set, bare key", key: "secret", header: "secret", wantStatus: http.StatusOK},
		{name: "key set, lowercase scheme", key: "secret", header: "bearer secret", wantStatus: http.StatusOK},
		{name: "key set, uppercase scheme", key: "secret", header: "BEARER secret", wantStatus: http.StatusOK},
		{name: "key set, lowercase scheme, wrong key", key: "secret", header: "bearer nope", wantStatus: http.StatusUnauthorized},
		{name: "key set, scheme only", key: "secret", header: "Bearer ", wantStatus: http.StatusUnauthorized},
		{name: "key set, right key", key: "secret", header: "Bearer secret", wantStatus: http.StatusOK},
		{name: "deprecated key, no header", deprecated: "old", wantStatus: http.StatusUnauthorized},
		{name: "deprecated key, right key", deprecated: "old", header: "Bearer old", wantStatus: http.StatusOK},
		{name: "new key wins over deprecated", key: "new", deprecated: "old", header: "Bearer old", wantStatus: http.StatusUnauthorized},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SLACK_MCP_API_KEY", tt.key)
			t.Setenv("SLACK_MCP_SSE_API_KEY", tt.deprecated)

			called := false
			h := RequireAPIKey(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				w.WriteHeader(http.StatusOK)
			}), zap.NewNop())

			req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
			if tt.header != "" {
				req.Header.Set("Authorization", tt.header)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			assert.Equal(t, tt.wantStatus, rec.Code)
			assert.Equal(t, tt.wantStatus == http.StatusOK, called)
			if tt.wantStatus == http.StatusUnauthorized {
				assert.Equal(t, "Bearer", rec.Header().Get("WWW-Authenticate"))
			}
		})
	}
}
