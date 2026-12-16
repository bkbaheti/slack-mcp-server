package server

import (
	"context"
	"errors"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// sessionInteractor lets the upload tool ask the human through the client of
// the current session (elicitation) and learn its project folder (roots). It
// works over stdio and streamable HTTP, because both go through the session in
// the request context.
type sessionInteractor struct {
	s *server.MCPServer
}

func newSessionInteractor(s *server.MCPServer) *sessionInteractor {
	return &sessionInteractor{s: s}
}

func clientCapabilities(ctx context.Context) (mcp.ClientCapabilities, bool) {
	session := server.ClientSessionFromContext(ctx)
	withInfo, ok := session.(server.SessionWithClientInfo)
	if !ok {
		return mcp.ClientCapabilities{}, false
	}
	return withInfo.GetClientCapabilities(), true
}

// SupportsElicitation is true only when the client declared elicitation when
// it initialised.
func (i *sessionInteractor) SupportsElicitation(ctx context.Context) bool {
	caps, ok := clientCapabilities(ctx)
	return ok && caps.Elicitation != nil
}

func (i *sessionInteractor) Elicit(ctx context.Context, req mcp.ElicitationRequest) (*mcp.ElicitationResult, error) {
	if !i.SupportsElicitation(ctx) {
		return nil, server.ErrElicitationNotSupported
	}
	return i.s.RequestElicitation(ctx, req)
}

// Roots returns no roots, and no error, when the client did not declare them.
func (i *sessionInteractor) Roots(ctx context.Context) ([]mcp.Root, error) {
	caps, ok := clientCapabilities(ctx)
	if !ok || caps.Roots == nil {
		return nil, nil
	}
	res, err := i.s.RequestRoots(ctx, mcp.ListRootsRequest{})
	if err != nil {
		if errors.Is(err, server.ErrRootsNotSupported) || errors.Is(err, server.ErrNoClientSession) {
			return nil, nil
		}
		return nil, err
	}
	if res == nil {
		return nil, nil
	}
	return res.Roots, nil
}
