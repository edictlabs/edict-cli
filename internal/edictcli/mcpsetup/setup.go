// Package mcpsetup writes and removes the Edict MCP server entry in the
// config files of developers' MCP clients.
//
// The entry is a remote (Streamable HTTP) server pointing at Edict's MCP
// endpoint, and nothing else: no token, no header. Each client signs the
// developer in through Edict's OAuth flow the first time it connects, and
// keeps the token in its own store.
//
// Every write is idempotent, preserves every other byte of the file, backs
// the file up first, and is atomic (a temporary file renamed into place).
package mcpsetup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/edictlabs/edict-cli/internal/edictcli/configfile"
)

// DefaultBaseURL is Edict's production origin.
const DefaultBaseURL = "https://platform.edictlabs.ai"

// MCPPath is the path of the Edict API's MCP endpoint on the Edict origin
// (it takes POST).
const MCPPath = "/api/v1/mcp"

// MCPURL validates an Edict origin and returns its MCP endpoint URL.
func MCPURL(base string) (string, error) {
	origin, err := Origin(base)
	if err != nil {
		return "", err
	}
	return origin + MCPPath, nil
}

// Origin validates an Edict origin and returns it as scheme://host. The
// origin must be https, or http on a loopback host for local development,
// with no path, query, fragment or user info: user info would put a
// credential in a client's config file or in a URL the CLI prints.
func Origin(base string) (string, error) {
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil {
		return "", fmt.Errorf("edict URL %q: %w", base, err)
	}
	if u.Host == "" || u.Opaque != "" {
		return "", fmt.Errorf("edict URL %q must be an origin such as %s", base, DefaultBaseURL)
	}
	if u.User != nil {
		return "", fmt.Errorf("edict URL must not contain a user name or password")
	}
	if u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return "", fmt.Errorf("edict URL %q must be an origin with no path or query, such as %s", base, DefaultBaseURL)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback(u.Hostname()) {
			return "", fmt.Errorf("edict URL %q must use https (http is allowed only for localhost)", base)
		}
	default:
		return "", fmt.Errorf("edict URL %q must use https", base)
	}
	return u.Scheme + "://" + u.Host, nil
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Status is what happened to one client.
type Status = configfile.Status

// Statuses.
const (
	Added     = configfile.Added
	Updated   = configfile.Updated
	Unchanged = configfile.Unchanged
	Removed   = configfile.Removed
	Absent    = configfile.Absent
	Failed    = configfile.Failed
	// Manual means the client is set up by hand; nothing was written.
	Manual Status = "manual"
)

// Outcome is the result for one client.
type Outcome struct {
	Client Client
	Path   string
	Status Status
	// Backup is the copy of the file made before it was changed.
	Backup string
	// PruneErr is why older backups of the file could not all be
	// removed. The change itself was written; it is a warning.
	PruneErr error
	// Diff is the change as a unified diff (always set when the file
	// changes or would change).
	Diff string
	// Message is the manual setup step, or why the client failed.
	Message string
}

// Options configures Install and Uninstall.
type Options struct {
	// Clients are client IDs. Empty selects every client that looks
	// installed.
	Clients []string
	// MCPURL is the entry's URL (from MCPURL). Install only.
	MCPURL string
	// DryRun computes the diffs and writes nothing.
	DryRun bool
	Loc    Locations
	// Now stamps backup names. Nil means time.Now.
	Now func() time.Time
	// Run runs a client's own command (Codex). Nil runs it on this machine.
	Run Runner
	// ClientOutput receives what a client's own command prints, such as
	// the sign-in link Codex shows.
	ClientOutput io.Writer
	// Interactive says a person is at a terminal. Without one, a client
	// whose setup opens a browser (Codex) is left for the person to run.
	Interactive bool
}

// ErrNoClient means no supported MCP client looks installed.
var ErrNoClient = errors.New("no supported MCP client found")

// Select resolves the client list. Unknown IDs are an error; an empty
// list means the detected clients, and none detected is an error.
func Select(ids []string, loc Locations) ([]Client, error) {
	if len(ids) == 0 {
		var out []Client
		for _, c := range Clients {
			if c.detect(loc) {
				out = append(out, c)
			}
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("%w; name one with --client (%s)", ErrNoClient, strings.Join(ClientIDs(), ", "))
		}
		return out, nil
	}
	seen := map[string]bool{}
	var out []Client
	for _, id := range ids {
		c, ok := clientByID(id)
		if !ok {
			return nil, fmt.Errorf("unknown client %q; supported: %s", id, strings.Join(ClientIDs(), ", "))
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, c)
		}
	}
	return out, nil
}

// Install writes the Edict entry for each selected client.
func Install(opts Options) ([]Outcome, error) {
	if opts.MCPURL == "" {
		return nil, errors.New("no MCP URL")
	}
	clients, err := Select(opts.Clients, opts.Loc)
	if err != nil {
		return nil, err
	}
	out := make([]Outcome, 0, len(clients))
	for _, c := range clients {
		if c.path == nil {
			out = append(out, Outcome{Client: c, Status: Manual, Message: c.manual(opts.MCPURL)})
			continue
		}
		if c.codexCLI {
			out = append(out, codexChange(c, opts, true))
			continue
		}
		value := c.entry(opts.MCPURL)
		path := c.path(opts.Loc)
		o := edit(c, path, opts, func(data []byte) ([]byte, Status, error) {
			return setEntry(data, c.container, ServerName, value)
		}, func(data []byte) error {
			raw, ok, err := lookupEntry(data, c.container, ServerName)
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("entry missing after edit")
			}
			same, err := configfile.ValueEqual(raw, value)
			if err != nil {
				return err
			}
			if !same {
				return errors.New("entry differs after edit")
			}
			return nil
		})
		out = append(out, o)
	}
	return out, nil
}

// Uninstall removes the Edict entry for each selected client. Other
// entries and settings are left as they are.
func Uninstall(opts Options) ([]Outcome, error) {
	clients, err := Select(opts.Clients, opts.Loc)
	if err != nil {
		return nil, err
	}
	out := make([]Outcome, 0, len(clients))
	for _, c := range clients {
		if c.path == nil {
			out = append(out, Outcome{Client: c, Status: Manual, Message: c.manualRemove()})
			continue
		}
		if c.codexCLI {
			out = append(out, codexChange(c, opts, false))
			continue
		}
		path := c.path(opts.Loc)
		o := edit(c, path, opts, func(data []byte) ([]byte, Status, error) {
			return deleteEntry(data, c.container, ServerName)
		}, func(data []byte) error {
			_, ok, err := lookupEntry(data, c.container, ServerName)
			if err != nil {
				return err
			}
			if ok {
				return errors.New("entry still present after edit")
			}
			return nil
		})
		out = append(out, o)
	}
	return out, nil
}

// editFunc changes a document and says what it did.
type editFunc func([]byte) ([]byte, Status, error)

// edit applies change to the file at path, verifies the result, and
// writes it with a backup unless this is a dry run.
func edit(c Client, path string, opts Options, change editFunc, verify func([]byte) error) Outcome {
	o := Outcome{Client: c, Path: path}
	if path == "" {
		o.Status, o.Message = Failed, "the user config directory could not be found"
		return o
	}
	status := Failed
	res, err := configfile.Edit(configfile.Change{
		Path: path,
		Apply: func(data []byte) ([]byte, bool, error) {
			next, st, err := change(data)
			if err != nil {
				return nil, false, err
			}
			status = st
			if st == Unchanged || st == Absent {
				return data, false, nil
			}
			return next, false, nil
		},
		Verify: func(data, next []byte) error {
			return errors.Join(verify(next), othersPreserved(data, next, c.container, ServerName))
		},
		Keep: func(data, next []byte) map[string]bool {
			return entryStrings(c.container, data, next)
		},
		DryRun: opts.DryRun,
		Now:    opts.Now,
	})
	if err != nil {
		o.Status, o.Message = Failed, err.Error()
		return o
	}
	o.Status, o.Backup, o.PruneErr, o.Diff = status, res.Backup, res.PruneErr, res.Diff
	return o
}

// entryStrings are the values a diff may show: the edict entry's "type"
// and "url" before and after the edit. A url is shown only if it is an
// Edict MCP URL MCPURL would produce, so a hand-written one carrying user
// info or a query stays redacted, as does anything else in the entry,
// such as a header someone added by hand.
func entryStrings(container string, docs ...[]byte) map[string]bool {
	keep := map[string]bool{}
	for _, d := range docs {
		if len(bytes.TrimSpace(d)) == 0 {
			continue
		}
		raw, ok, err := lookupEntry(d, container, ServerName)
		if err != nil || !ok {
			continue
		}
		var e struct {
			Type string `json:"type"`
			URL  string `json:"url"`
		}
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		if e.Type != "" {
			keep[e.Type] = true
		}
		if isEdictMCPURL(e.URL) {
			keep[e.URL] = true
		}
	}
	return keep
}

// isEdictMCPURL reports whether s is exactly what MCPURL returns for
// some origin.
func isEdictMCPURL(s string) bool {
	origin, ok := strings.CutSuffix(s, MCPPath)
	if !ok {
		return false
	}
	want, err := MCPURL(origin)
	return err == nil && want == s
}
