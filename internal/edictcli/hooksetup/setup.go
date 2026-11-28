// Package hooksetup installs and removes edict's redirect hook in the
// config files of developers' coding agent clients: Claude Code, Codex,
// Cursor and VS Code.
//
// The hook steers raw cloud and infrastructure commands (aws, terraform,
// kubectl and the rest, see internal/edictcli/hook) to Edict. It is
// steering, not a security boundary: what keeps the cloud safe is that
// agents hold no cloud credentials. Where a client can fail closed (block
// the shell command when the hook is missing, crashes or times out) the
// installer turns that on; where it cannot, the installer and the help
// say so.
//
// Every write is idempotent, preserves every other byte of the file,
// backs the file up first, and is atomic; see configfile.
package hooksetup

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/edictlabs/edict-cli/internal/edictcli/configfile"
)

// Outcome is the result for one client.
type Outcome struct {
	Client Client
	Path   string
	Status configfile.Status
	// FileRemoved reports that uninstall deleted the file, which held
	// nothing but edict's hook.
	FileRemoved bool
	// Backup is the copy of the file made before it was changed.
	Backup string
	// PruneErr is why older backups of the file could not all be
	// removed. The change itself was written; it is a warning.
	PruneErr error
	// Diff is the change as a unified diff, set when the file changes or
	// would change.
	Diff string
	// Message is why the client failed.
	Message string
}

// Options configures Install and Uninstall.
type Options struct {
	// Client is the client ID.
	Client string
	// DryRun computes the diff and writes nothing.
	DryRun bool
	Loc    Locations
	// Now stamps backup names. Nil means time.Now.
	Now func() time.Time
}

// Install adds edict's hook to the client's config.
func Install(opts Options) (Outcome, error) {
	return run(opts, true)
}

// Uninstall removes edict's hook from the client's config, and nothing
// else.
func Uninstall(opts Options) (Outcome, error) {
	return run(opts, false)
}

func run(opts Options, installing bool) (Outcome, error) {
	c, ok := ClientByID(opts.Client)
	if !ok {
		return Outcome{}, fmt.Errorf("unknown client %q; supported: %s", opts.Client, strings.Join(ClientIDs(), ", "))
	}
	o := Outcome{Client: c}
	path, err := c.path(opts.Loc)
	if err != nil {
		o.Status, o.Message = configfile.Failed, err.Error()
		return o, nil
	}
	o.Path = path
	entry := c.entry(Command(c.ID))
	status := configfile.Failed
	res, err := configfile.Edit(configfile.Change{
		Path: path,
		Apply: func(data []byte) ([]byte, bool, error) {
			var (
				next   []byte
				remove bool
				err    error
			)
			if installing {
				next, status, err = c.install(data, entry)
			} else {
				next, remove, status, err = c.uninstall(data)
			}
			return next, remove, err
		},
		Verify: func(oldData, newData []byte) error {
			return c.verify(oldData, newData, entry, installing)
		},
		Keep: func(oldData, newData []byte) map[string]bool {
			return c.keep(entry, oldData, newData)
		},
		DryRun: opts.DryRun,
		Now:    opts.Now,
	})
	if err != nil {
		o.Status, o.Message = configfile.Failed, err.Error()
		return o, nil
	}
	o.Status, o.FileRemoved, o.Backup, o.PruneErr, o.Diff = status, res.Removed, res.Backup, res.PruneErr, res.Diff
	return o, nil
}

// Render writes the outcome with its diff and, after an install, the
// client's fail-closed behaviour and next step. It returns whether the
// client succeeded.
func Render(w io.Writer, o Outcome, dryRun bool, installing bool) (bool, error) {
	var b strings.Builder
	name := o.Client.Name
	ok := true
	switch o.Status {
	case configfile.Added, configfile.Updated, configfile.Removed:
		verbs := map[configfile.Status][2]string{
			configfile.Added:   {"would add", "added"},
			configfile.Updated: {"would update", "updated"},
			configfile.Removed: {"would remove", "removed"},
		}[o.Status]
		v := verbs[1]
		if dryRun {
			v = verbs[0]
		}
		prep := "in"
		if o.Status == configfile.Removed {
			prep = "from"
		}
		fmt.Fprintf(&b, "%s: %s the edict hook %s %s\n", name, v, prep, o.Path)
		if o.FileRemoved {
			fmt.Fprintf(&b, "  the file held only the edict hook, so it is %s\n", map[bool]string{true: "would be deleted", false: "deleted"}[dryRun])
		}
		if o.Backup != "" {
			fmt.Fprintf(&b, "  backup: %s\n", o.Backup)
		}
		b.WriteString(indent(o.Diff))
	case configfile.Unchanged:
		fmt.Fprintf(&b, "%s: %s already has the edict hook; nothing to do\n", name, o.Path)
	case configfile.Absent:
		fmt.Fprintf(&b, "%s: %s has no edict hook; nothing to do\n", name, o.Path)
	default:
		ok = false
		fmt.Fprintf(&b, "%s: failed: %s\n", name, o.Message)
	}
	if ok && installing {
		fmt.Fprintf(&b, "\nFails closed: %s.\n", o.Client.FailClosed)
		if !dryRun {
			fmt.Fprintf(&b, "%s\n", o.Client.Note)
		}
		b.WriteString("This hook steers agents to Edict; it is not a security boundary.\n")
	}
	if dryRun {
		b.WriteString("\nDry run: nothing was written.\n")
	}
	_, err := io.WriteString(w, b.String())
	return ok, err
}

func indent(diff string) string {
	if diff == "" {
		return ""
	}
	var b strings.Builder
	for _, line := range strings.SplitAfter(diff, "\n") {
		if line != "" {
			b.WriteString("    ")
			b.WriteString(line)
		}
	}
	return b.String()
}
