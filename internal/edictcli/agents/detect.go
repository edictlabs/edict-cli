// Package agents tells which coding agents look installed on this machine.
// The MCP and hook installers share it, so both find the same agents.
package agents

import (
	"os"
	"path/filepath"
)

// Paths are the directories agent configs live under.
type Paths struct {
	// Home is the user's home directory.
	Home string
	// ConfigDir is os.UserConfigDir, or "" when unknown.
	ConfigDir string
	// ClaudeConfigDir is $CLAUDE_CONFIG_DIR when set.
	ClaudeConfigDir string
	// CodexHome is $CODEX_HOME when set.
	CodexHome string
}

// ClaudeCode reports whether Claude Code looks installed.
func ClaudeCode(p Paths) bool {
	if p.ClaudeConfigDir != "" {
		return exists(p.ClaudeConfigDir)
	}
	return exists(filepath.Join(p.Home, ".claude")) || exists(filepath.Join(p.Home, ".claude.json"))
}

// Codex reports whether Codex looks installed.
func Codex(p Paths) bool {
	if p.CodexHome != "" {
		return exists(p.CodexHome)
	}
	return exists(filepath.Join(p.Home, ".codex"))
}

// Cursor reports whether Cursor looks installed.
func Cursor(p Paths) bool { return exists(filepath.Join(p.Home, ".cursor")) }

// VSCode reports whether VS Code looks installed.
func VSCode(p Paths) bool {
	return p.ConfigDir != "" && exists(filepath.Join(p.ConfigDir, "Code", "User"))
}

// ClaudeDesktop reports whether Claude Desktop looks installed.
func ClaudeDesktop(p Paths) bool {
	return p.ConfigDir != "" && exists(filepath.Join(p.ConfigDir, "Claude"))
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
