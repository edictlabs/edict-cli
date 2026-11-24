package mcpsetup

import (
	"fmt"
	"io"
	"strings"
)

// signInNote follows an install that configured at least one client.
const signInNote = "Each client signs you in to Edict in your browser the first time it connects " +
	"(OAuth). No token is written to these files. Restart the client to pick up the change; " +
	"in Claude Code you can also run /mcp."

// Render writes one line per outcome, with the diff after each change,
// and returns whether every client succeeded.
func Render(w io.Writer, outcomes []Outcome, dryRun bool) (bool, error) {
	var b strings.Builder
	ok, configured := true, false
	for _, o := range outcomes {
		name := o.Client.Name
		switch o.Status {
		case Added, Updated, Removed:
			verb := map[Status][2]string{
				Added:   {"would add", "added"},
				Updated: {"would update", "updated"},
				Removed: {"would remove", "removed"},
			}[o.Status]
			prep := "in"
			if o.Status == Removed {
				prep = "from"
			}
			v := verb[1]
			if dryRun {
				v = verb[0]
			}
			fmt.Fprintf(&b, "%s: %s the %s entry %s %s\n", name, v, ServerName, prep, o.Path)
			if o.Backup != "" {
				fmt.Fprintf(&b, "  backup: %s\n", o.Backup)
			}
			b.WriteString(indent(o.Diff))
			configured = configured || o.Status != Removed
		case Unchanged:
			fmt.Fprintf(&b, "%s: %s already has the %s entry; nothing to do\n", name, o.Path, ServerName)
			configured = true
		case Absent:
			fmt.Fprintf(&b, "%s: %s has no %s entry; nothing to do\n", name, o.Path, ServerName)
		case Manual:
			fmt.Fprintf(&b, "%s: set up by hand. %s\n", name, o.Message)
		default:
			ok = false
			fmt.Fprintf(&b, "%s: failed: %s\n", name, o.Message)
		}
	}
	if configured && !dryRun {
		b.WriteString("\n")
		b.WriteString(signInNote)
		b.WriteString("\n")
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
