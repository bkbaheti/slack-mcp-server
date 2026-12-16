package handler

import "github.com/mark3labs/mcp-go/mcp"

// resourceURI returns the URI the client asked for, so that a resource
// registered under a configured workspace name answers with that same URI.
// The fallback is the URI built from the Slack workspace subdomain.
func resourceURI(request mcp.ReadResourceRequest, fallback string) string {
	if request.Params.URI != "" {
		return request.Params.URI
	}
	return fallback
}
