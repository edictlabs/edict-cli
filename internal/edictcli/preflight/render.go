package preflight

import (
	"fmt"
	"io"
	"strings"
)

// Explanations of each result, in plain words.
const (
	keylessText = "None found: preflight found no cloud credentials in the places it checks. It cannot check " +
		"everything, such as files in other locations, other users or other machines, so this " +
		"does not prove there are none. Changes made through Edict follow your org's rules, " +
		"a person approves what needs approval, and each run gets a credential scoped to that " +
		"one call and a receipt."
	governedText = "Governed path: cloud credentials were found on this machine. Edict is the " +
		"governed path, the one where your org's rules, approvals and receipts apply, but an " +
		"agent running here could use these credentials to act around it. The edict hook " +
		"steers agents to Edict; it is not a boundary. To get a clean result, remove " +
		"the credentials listed above or keep them out of the sessions your agents run in, " +
		"then run edict preflight again."
	incompleteText = "Not established: nothing was found, but the checks listed above could " +
		"not run, so a clean result is not confirmed. Fix what stopped them and run " +
		"edict preflight again."
	privacyText = "Preflight checked names and file presence only: it opened no credential " +
		"file and kept no variable's value. Nothing was stored or sent to Edict."
	privacyIdentityText = " With --identity, the aws CLI ran as it always does: it read its own " +
		"configuration and called AWS STS, and preflight kept only the account and ARN it printed."
)

// Explain returns the plain-words meaning of a result.
func Explain(r Result) string {
	switch r {
	case Keyless:
		return keylessText
	case GovernedPath:
		return governedText
	default:
		return incompleteText
	}
}

// RenderText writes the human-readable report.
func RenderText(w io.Writer, r Report) error {
	var b strings.Builder
	fmt.Fprintf(&b, "edict preflight: %s\n", label(r.Result))
	if len(r.Found) > 0 {
		b.WriteString("\nFound on this machine:\n")
		for _, f := range r.Found {
			fmt.Fprintf(&b, "  - %s (%s): %s\n", f.Name, f.Source, f.Detail)
		}
	}
	if len(r.Unchecked) > 0 {
		b.WriteString("\nCould not check:\n")
		for _, u := range r.Unchecked {
			fmt.Fprintf(&b, "  - %s (%s): %s\n", u.Name, u.Source, u.Reason)
		}
	}
	b.WriteString("\n")
	b.WriteString(wrap(Explain(r.Result), 76))
	switch {
	case r.Identity != nil:
		fmt.Fprintf(&b, "\nIdentity from your aws CLI:\n  account %s\n  %s\n", r.Identity.Account, r.Identity.ARN)
	case r.IdentityError != "":
		b.WriteString("\n")
		b.WriteString(wrap("Identity check failed: "+r.IdentityError, 76))
	}
	b.WriteString("\n")
	privacy := privacyText
	if r.Identity != nil || r.IdentityError != "" {
		privacy += privacyIdentityText
	}
	b.WriteString(wrap(privacy, 76))
	_, err := io.WriteString(w, b.String())
	return err
}

func label(r Result) string {
	switch r {
	case Keyless:
		return "none found"
	case GovernedPath:
		return "governed path"
	default:
		return "incomplete"
	}
}

// wrap breaks text into lines of at most width runes at spaces.
func wrap(text string, width int) string {
	var b strings.Builder
	line := 0
	for i, word := range strings.Fields(text) {
		n := len([]rune(word))
		if i > 0 {
			if line+1+n > width {
				b.WriteString("\n")
				line = 0
			} else {
				b.WriteString(" ")
				line++
			}
		}
		b.WriteString(word)
		line += n
	}
	b.WriteString("\n")
	return b.String()
}
