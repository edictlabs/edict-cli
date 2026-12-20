package edictcli

import (
	"bufio"
	"errors"
	"io"
	"os"
	"time"
)

// agentMarkers are environment variables coding agents set in the shells
// they run commands in. When one is set, edict behaves as for an agent even
// at a terminal: no prompts, no animation, no colour, candidates as JSON.
var agentMarkers = []string{
	"AI_AGENT",                  // a shared convention; Claude Code and GitHub Copilot set it
	"CLAUDECODE",                // Claude Code
	"CLAUDE_CODE_CHILD_SESSION", // Claude Code tool subprocesses
	"CODEX_CI",                  // Codex
	"CODEX_THREAD_ID",           // Codex
	"CODEX_SANDBOX",             // Codex, inside its sandbox
	"CURSOR_AGENT",              // Cursor's agent shells
	"GEMINI_CLI",                // Gemini CLI
	"CLINE_ACTIVE",              // Cline
}

// agentMode reports whether edict is being run by a coding agent:
// EDICT_AGENT=1, or one of agentMarkers set, unless EDICT_INTERACTIVE=1
// asks for the interactive views (for a person whose shell carries a
// marker).
func agentMode() bool {
	if os.Getenv("EDICT_INTERACTIVE") == "1" {
		return false
	}
	if os.Getenv("EDICT_AGENT") == "1" {
		return true
	}
	for _, name := range agentMarkers {
		if os.Getenv(name) != "" {
			return true
		}
	}
	return false
}

// promptTimeout is how long a picker or prompt waits for a keypress before
// it gives up and prints the choices, so an agent that reached a prompt is
// never left waiting.
var promptTimeout = 30 * time.Second

// errNoAnswer means nobody answered a picker or prompt in time.
var errNoAnswer = errors.New("no answer")

// readLine reads one line of an answer, or returns errNoAnswer after
// promptTimeout.
func readLine(stdin io.Reader) (string, error) {
	in := lines(stdin)
	type result struct {
		line string
		ok   bool
		err  error
	}
	got := make(chan result, 1)
	go func() {
		ok := in.Scan()
		got <- result{in.Text(), ok, in.Err()}
	}()
	select {
	case r := <-got:
		if !r.ok {
			if r.err == nil {
				r.err = io.EOF
			}
			return "", r.err
		}
		return r.line, nil
	case <-time.After(promptTimeout):
		return "", errNoAnswer
	}
}

// scanner is the line reader for stdin, kept so that answers typed ahead
// are not lost between two questions.
var scanner struct {
	src io.Reader
	in  *bufio.Scanner
}

func lines(stdin io.Reader) *bufio.Scanner {
	if scanner.src != stdin {
		scanner.src, scanner.in = stdin, bufio.NewScanner(stdin)
	}
	return scanner.in
}
