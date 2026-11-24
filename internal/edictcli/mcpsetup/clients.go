package mcpsetup

import (
	"os"
	"path/filepath"
)

// ServerName is the key the Edict entry has in every client's config.
const ServerName = "edict"

// Locations are the directories client configs live under.
type Locations struct {
	// Home is the user's home directory.
	Home string
	// ConfigDir is os.UserConfigDir: ~/Library/Application Support on
	// macOS, $XDG_CONFIG_HOME or ~/.config on Linux, %AppData% on Windows.
	ConfigDir string
	// ClaudeConfigDir is $CLAUDE_CONFIG_DIR when set, which moves Claude
	// Code's ~/.claude.json into that directory
	// (https://code.claude.com/docs/en/claude-directory).
	ClaudeConfigDir string
}

// Client is one MCP client the helper configures.
type Client struct {
	// ID is the --client name.
	ID string
	// Name is the product name shown to the developer.
	Name string
	// Source is the documentation the location and format come from.
	Source string
	// Where says, for help text, what the helper writes for this client.
	Where string

	// path is the config file, or "" when its directory is unknown; nil
	// for a client configured by hand.
	path func(Locations) string
	// detect reports whether the client looks installed.
	detect func(Locations) bool
	// container is the object that holds server entries.
	container string
	// entry is the server entry for an MCP URL.
	entry func(mcpURL string) any
	// manual is the setup a client needs when no file can be written.
	manual       func(mcpURL string) string
	manualRemove func() string
}

// httpEntry is the "type": "http" remote entry Claude Code and VS Code
// use. Field order is the order written.
type httpEntry struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

// urlEntry is Cursor's remote entry: a url and no command.
type urlEntry struct {
	URL string `json:"url"`
}

// Clients are the supported clients, in the order they are configured.
//
// No entry carries a token or header. Edict's MCP endpoint is an OAuth
// protected resource with dynamic client registration (RFC 9728 metadata
// at /.well-known/oauth-protected-resource/api/v1/mcp), and each client
// runs the browser sign-in itself on first connect and keeps the token in
// its own store.
var Clients = []Client{
	{
		ID:    "claude-code",
		Where: "~/.claude.json (mcpServers; under $CLAUDE_CONFIG_DIR when set)",
		Name:  "Claude Code",
		// User scope: the top-level "mcpServers" of ~/.claude.json, the
		// file `claude mcp add --scope user` writes. Remote entries are
		// {"type": "http", "url": ...}; OAuth runs on first use or /mcp.
		Source:    "https://code.claude.com/docs/en/mcp",
		container: "mcpServers",
		path: func(l Locations) string {
			if l.ClaudeConfigDir != "" {
				return filepath.Join(l.ClaudeConfigDir, ".claude.json")
			}
			return filepath.Join(l.Home, ".claude.json")
		},
		detect: func(l Locations) bool {
			if l.ClaudeConfigDir != "" {
				return exists(l.ClaudeConfigDir)
			}
			return exists(filepath.Join(l.Home, ".claude.json")) || exists(filepath.Join(l.Home, ".claude"))
		},
		entry: func(u string) any { return httpEntry{Type: "http", URL: u} },
	},
	{
		ID:    "cursor",
		Where: "~/.cursor/mcp.json (mcpServers)",
		Name:  "Cursor",
		// Global config ~/.cursor/mcp.json, "mcpServers"; a remote server
		// is an entry with a "url". Cursor discovers OAuth from the server.
		Source:    "https://cursor.com/docs/context/mcp",
		container: "mcpServers",
		path:      func(l Locations) string { return filepath.Join(l.Home, ".cursor", "mcp.json") },
		detect:    func(l Locations) bool { return exists(filepath.Join(l.Home, ".cursor")) },
		entry:     func(u string) any { return urlEntry{URL: u} },
	},
	{
		ID:    "vscode",
		Where: "Code/User/mcp.json in your user config dir (servers)",
		Name:  "VS Code",
		// The user-profile mcp.json (MCP: Open User Configuration), under
		// the profile's User directory, in the VS Code format: top-level
		// "servers", remote entries {"type": "http", "url": ...}. VS Code
		// runs the OAuth flow in the browser on first connect.
		Source:    "https://code.visualstudio.com/docs/agents/reference/mcp-configuration",
		container: "servers",
		path: func(l Locations) string {
			if l.ConfigDir == "" {
				return ""
			}
			return filepath.Join(l.ConfigDir, "Code", "User", "mcp.json")
		},
		detect: func(l Locations) bool { return l.ConfigDir != "" && exists(filepath.Join(l.ConfigDir, "Code", "User")) },
		entry:  func(u string) any { return httpEntry{Type: "http", URL: u} },
	},
	{
		ID:    "claude-desktop",
		Where: "no file: prints the steps to add Edict as a custom connector",
		Name:  "Claude Desktop",
		// claude_desktop_config.json holds local (stdio) servers only.
		// Remote servers are added as custom connectors in the app, and
		// Claude connects to them from Anthropic's cloud, so there is no
		// file to write.
		Source: "https://support.claude.com/en/articles/11175166-getting-started-with-custom-connectors-using-remote-mcp",
		detect: func(l Locations) bool { return l.ConfigDir != "" && exists(filepath.Join(l.ConfigDir, "Claude")) },
		manual: func(u string) string {
			return "Claude Desktop adds remote servers as connectors, not in claude_desktop_config.json. " +
				"In Claude Desktop open Settings, Connectors, Add custom connector; name it Edict, enter " + u +
				", add it, then choose Connect to sign in to Edict in your browser."
		},
		manualRemove: func() string {
			return "In Claude Desktop open Settings, Connectors, and remove the Edict connector."
		},
	},
}

// ClientIDs lists the --client names.
func ClientIDs() []string {
	ids := make([]string, 0, len(Clients))
	for _, c := range Clients {
		ids = append(ids, c.ID)
	}
	return ids
}

func clientByID(id string) (Client, bool) {
	for _, c := range Clients {
		if c.ID == id {
			return c, true
		}
	}
	return Client{}, false
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
