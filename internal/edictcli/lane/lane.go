// Package lane holds the CLI's view of Edict change requests: the fields
// of the status document the MCP tools return, the exit code for each
// outcome, and the text the CLI prints for them. With --json the CLI
// prints the server's document unchanged, so these types only need the
// fields the CLI reads.
package lane

import (
	"encoding/json"
	"time"
	"unicode"
)

// Exit codes by outcome. 2 is never used: coding-agent hooks read 2 as
// "block this command".
const (
	ExitDone      = 0 // executed, or a read succeeded
	ExitError     = 1 // usage, network or server error
	ExitChoose    = 3 // an id is missing or ambiguous; candidates on stdout
	ExitWaiting   = 4 // waiting for approval, or still running
	ExitRefused   = 5 // refused, denied, expired or cancelled: it did not run
	ExitFailed    = 6 // failed, or paused for an operator
	ExitSignedOut = 7 // not signed in
)

// Status is an envelope's status document (the status tool's result).
type Status struct {
	EnvelopeID  string     `json:"envelope_id"`
	State       string     `json:"state"`
	Summary     string     `json:"summary"`
	Tier        string     `json:"tier,omitempty"`
	Approvals   *Approvals `json:"approvals,omitempty"`
	WaitingOn   []Person   `json:"waiting_on"`
	ApprovalURL string     `json:"approval_url,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	ReceiptID   string     `json:"receipt_id,omitempty"`
	Undo        *Undo      `json:"undo,omitempty"`
	Refusal     *Problem   `json:"refusal,omitempty"`
	Pause       *Pause     `json:"pause,omitempty"`
	Failure     *Failure   `json:"failure,omitempty"`
	NextStep    string     `json:"next_step"`
	// LinkWithheld is added by the CLI, never sent by Edict: in --json
	// output it says which link Edict sent was left out for not being on
	// the configured origin.
	LinkWithheld string `json:"link_withheld,omitempty"`
}

// Approvals is the progress toward the approvals a change needs.
type Approvals struct {
	Received int `json:"received"`
	Required int `json:"required"`
}

// Person is an approver.
type Person struct {
	DisplayName string `json:"display_name"`
}

// Undo says whether an executed action can be undone.
type Undo struct {
	Available bool   `json:"available"`
	Summary   string `json:"summary,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// Problem is Edict's error and refusal document.
type Problem struct {
	Code   string `json:"code"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Remedy string `json:"remedy"`
	Rule   string `json:"rule,omitempty"`
}

// Pause is a step waiting for an operator.
type Pause struct {
	Reason      string `json:"reason"`
	OperatorURL string `json:"operator_url,omitempty"`
}

// Failure is why execution did not complete.
type Failure struct {
	Code   string `json:"code"`
	Reason string `json:"reason"`
	Step   int    `json:"step,omitempty"`
}

// List is the list_pending result.
type List struct {
	Items []json.RawMessage `json:"items"`
}

// Terminal reports whether the state is final.
func Terminal(state string) bool {
	switch state {
	case "executed", "failed", "denied", "refused", "expired", "cancelled":
		return true
	}
	return false
}

// Exit returns the exit code for a status.
func (s Status) Exit() int {
	switch {
	case s.State == "executed":
		return ExitDone
	case s.State == "failed" || s.Pause != nil:
		return ExitFailed
	case s.State == "refused" || s.State == "denied" || s.State == "expired" || s.State == "cancelled":
		return ExitRefused
	}
	return ExitWaiting
}

// Mark is the symbol and word for a state, so meaning never rests on
// colour alone.
func Mark(state string) string {
	switch state {
	case "executed":
		return "ok done"
	case "awaiting_approval":
		return ".. waiting for approval"
	case "proposed", "verified":
		return ".. checking"
	case "approved":
		return ".. approved, starting"
	case "executing":
		return ".. running"
	case "refused":
		return "x  refused"
	case "denied":
		return "x  denied"
	case "expired":
		return "x  expired"
	case "cancelled":
		return "x  cancelled"
	case "failed":
		return "!! failed"
	}
	return "?  " + Clean(state)
}

// Short is the first 8 characters of an id, for lists, cleaned like any
// other server text.
func Short(id string) string {
	r := []rune(Clean(id))
	if len(r) > 8 {
		return string(r[:8])
	}
	return string(r)
}

// Clean keeps server text to printable characters on one line, so it
// cannot move the cursor, change the terminal, or reorder or hide what a
// person reads: control characters, format characters (text-direction
// overrides and isolates, zero-width characters) and line or paragraph
// separators are dropped.
func Clean(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			out = append(out, ' ')
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0), unicode.Is(unicode.Cf, r), r == '\u2028', r == '\u2029':
		default:
			out = append(out, r)
		}
	}
	return string(out)
}

// Environment is one row of the list_environments result.
type Environment struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Region string `json:"region"`
}

// EnvelopeRow is the part of a change request in Edict's list of requests
// that the receipt picker reads.
type EnvelopeRow struct {
	ID        string    `json:"id"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
	Facts     *struct {
		Plan struct {
			Summary string `json:"summary"`
		} `json:"plan"`
	} `json:"facts"`
	Links struct {
		ReceiptID string `json:"receipt_id"`
	} `json:"links"`
}
