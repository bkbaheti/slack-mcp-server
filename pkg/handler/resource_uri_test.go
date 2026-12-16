package handler

import (
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
)

func TestUnitResourceURI(t *testing.T) {
	var req mcp.ReadResourceRequest
	assert.Equal(t, "slack://acme/channels", resourceURI(req, "slack://acme/channels"), "no URI in the request: fallback")

	req.Params.URI = "slack://hw/channels"
	assert.Equal(t, "slack://hw/channels", resourceURI(req, "slack://acme/channels"), "the requested URI is echoed")
}
