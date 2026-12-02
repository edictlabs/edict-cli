package hook

// The Edict MCP tools a steered agent is told to call instead of the
// command it tried. The names match the tools the Edict MCP server serves
// (see the MCP tools reference at docs.edictlabs.ai).
const (
	// MCPToolRequestChange opens a change request.
	MCPToolRequestChange = "request_change"
	// MCPToolStatus reports where a pending request stands.
	MCPToolStatus = "status"
	// MCPToolListResources lists the resources of one environment.
	MCPToolListResources = "list_resources"
	// MCPToolGetEnvironment reads one environment.
	MCPToolGetEnvironment = "get_environment"
	// MCPToolListDiscoveredResources lists an account's discovered inventory.
	MCPToolListDiscoveredResources = "list_discovered_resources"
)
