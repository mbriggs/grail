package mcptest

import sdk "github.com/modelcontextprotocol/go-sdk/mcp"

// TryCall is Call for a server that is broken.
func (a *Agent) TryCall(tool string) (*sdk.CallToolResult, error) {
	return a.session.CallTool(a.t.Context(), &sdk.CallToolParams{Name: tool})
}
