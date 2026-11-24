package hook

// The Edict MCP tools a steered agent is told to call instead of the
// command it tried. The names must match the tools the Edict MCP server
// serves. The CLI keeps its own copy so it links no server package; a
// server-side test pins these to the server's tool names, so a rename on
// the server fails there instead of leaving the deny reason pointing at a
// tool that no longer exists.
const (
	// MCPToolRequestChange opens a change request.
	MCPToolRequestChange = "request_change"
	// MCPToolStatus reports where a pending request stands.
	MCPToolStatus = "status"
)
