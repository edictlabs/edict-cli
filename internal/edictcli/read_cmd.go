package edictcli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/edictlabs/edict-cli/internal/edictcli/auth"
	"github.com/edictlabs/edict-cli/internal/edictcli/lane"
	"github.com/edictlabs/edict-cli/internal/edictcli/mcpclient"
	"github.com/edictlabs/edict-cli/internal/edictcli/tui"
)

const readUsage = `Usage:
  edict status [ID] [--wait] [--timeout DURATION] [--json] [--url URL]
  edict pending [--json] [--url URL]
  edict receipt [ID] [--json] [--url URL]
  edict environments [NAME] [--json] [--url URL]

status shows one change request. Without an ID it lists your changes in
progress to choose from. In a terminal it follows the change as it moves
and shows its receipt when it finishes; press Ctrl-C to stop watching
(the change carries on). --wait does the same without a terminal: it
returns once the change has finished, or after --timeout (default 30m).

pending lists the changes waiting for your approval, each with its link.
You approve in the Edict web app with your passkey; edict cannot approve.

receipt shows the receipt of a finished change. Without an ID it lists
your recent receipts to choose from.

environments lists your environments, or shows the one named NAME (a
name or an id).

You never need an ID: leave it out and pick from the list. When edict is
not in a terminal, or with --json, it never asks: a missing or ambiguous
ID prints {"needs_choice": ..., "candidates": [...]} and exits 3 (or 0
when there is nothing to choose from, with an empty list).

--json prints Edict's own documents, the same ones its MCP tools return,
including approval_url and next_step. When Edict refuses a request, its
problem document goes to stdout with exit 1; errors edict hits itself
(network, sign-in, usage) go to stderr as text.

Run edict login first.

Exit codes:
  0  done, or the read succeeded
  1  error
  3  an ID is needed: candidates are on stdout
  4  waiting for approval, or still running
  5  refused, denied, expired or cancelled: the change did not run
  6  failed, or paused for an operator
  7  not signed in: run edict login
`

type readFlags struct {
	origin  string
	asJSON  bool
	wait    bool
	timeout time.Duration
	arg     string
}

func parseReadFlags(cmd string, args []string, stdout, stderr io.Writer) (readFlags, int, bool) {
	fs := flag.NewFlagSet("edict "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	base := fs.String("url", "", "")
	asJSON := fs.Bool("json", false, "")
	var wait *bool
	var timeout *time.Duration
	if cmd == "status" {
		wait = fs.Bool("wait", false, "")
		timeout = fs.Duration("timeout", followTimeout, "")
	}
	// Flags may come before or after the one argument.
	var rest []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return readFlags{}, emit(stdout, readUsage), false
			}
			return readFlags{}, usageError(stderr, readUsage), false
		}
		args = fs.Args()
		if len(args) > 0 {
			rest = append(rest, args[0])
			args = args[1:]
		}
	}
	allowArg := cmd != "pending"
	if len(rest) > 1 || (!allowArg && len(rest) == 1) {
		return readFlags{}, usageError(stderr, fmt.Sprintf("edict %s: unexpected argument %q\n", cmd, rest[len(rest)-1])), false
	}
	origin, err := reportOrigin(*base)
	if err != nil {
		return readFlags{}, usageError(stderr, fmt.Sprintf("edict %s: %v\n", cmd, err)), false
	}
	f := readFlags{origin: origin, asJSON: *asJSON}
	if len(rest) == 1 {
		f.arg = rest[0]
	}
	if wait != nil {
		f.wait, f.timeout = *wait, *timeout
		if f.timeout <= 0 {
			return readFlags{}, usageError(stderr, "edict status: --timeout must be more than 0\n"), false
		}
	}
	return f, 0, true
}

// callFailed reports an error and returns its exit code: 7 when the
// sign-in is missing or refused.
func callFailed(stderr io.Writer, cmd string, err error) int {
	if errors.Is(err, auth.ErrSignedOut) || errors.Is(err, mcpclient.ErrUnauthorized) {
		return max(emit(stderr, fmt.Sprintf("edict %s: %v\n", cmd, err)), lane.ExitSignedOut)
	}
	return failure(stderr, "edict %s: %v\n", cmd, err)
}

// toolProblem reports a refusal a tool returned and exits 1.
func toolProblem(stdout, stderr io.Writer, cmd string, asJSON bool, raw json.RawMessage) int {
	if asJSON {
		return max(emit(stdout, string(raw)+"\n"), lane.ExitError)
	}
	var p lane.Problem
	if err := json.Unmarshal(raw, &p); err != nil {
		p.Detail = "Edict refused the request, and its reason could not be read"
	}
	msg := fmt.Sprintf("edict %s: %s\n", cmd, lane.Clean(p.Detail))
	if p.Remedy != "" {
		msg += "  What you can do: " + lane.Clean(p.Remedy) + "\n"
	}
	return max(emit(stderr, msg), lane.ExitError)
}

// needsChoice prints the candidates for a missing or ambiguous id and
// exits 3, or exits 0 when there is nothing to choose from.
func needsChoice(stdout io.Writer, what string, candidates any, n int) int {
	b, err := json.MarshalIndent(map[string]any{"needs_choice": what, "candidates": candidates}, "", "  ")
	if err != nil {
		return lane.ExitError
	}
	code := emit(stdout, string(b)+"\n")
	if n == 0 {
		return code
	}
	return max(code, lane.ExitChoose)
}

// statuses decodes a list's items, leaving out any that cannot be read
// and saying how many on stderr.
func statuses(stderr io.Writer, cmd string, items []json.RawMessage) ([]lane.Status, []json.RawMessage) {
	var out []lane.Status
	var raws []json.RawMessage
	for _, raw := range items {
		var s lane.Status
		if err := json.Unmarshal(raw, &s); err != nil {
			continue
		}
		out, raws = append(out, s), append(raws, raw)
	}
	if skipped := len(items) - len(out); skipped > 0 {
		_ = emit(stderr, fmt.Sprintf("edict %s: left out %d item(s) Edict sent that could not be read\n", cmd, skipped))
	}
	return out, raws
}

// listFailed reports a failed environment list: a refusal as any other
// refusal, anything else as a call failure.
func listFailed(stdout, stderr io.Writer, cmd string, asJSON bool, err error) int {
	var refused *errRefused
	if errors.As(err, &refused) {
		return toolProblem(stdout, stderr, cmd, asJSON, refused.problem)
	}
	return callFailed(stderr, cmd, err)
}

// pickFailed reports a picker that ended without a choice. When nobody
// answered in time it prints the candidates, as without a terminal, and
// exits 3; any other failure exits 1.
func pickFailed(stdout, stderr io.Writer, cmd, what string, candidates any, n int, err error) int {
	if errors.Is(err, errNoAnswer) {
		code := emit(stderr, fmt.Sprintf("edict %s: no answer in %s; the choices follow\n", cmd, promptTimeout))
		return max(code, needsChoice(stdout, what, candidates, n), lane.ExitChoose)
	}
	return failure(stderr, "edict %s: could not show the choices: %v\n", cmd, err)
}

func printJSON(stdout io.Writer, raw json.RawMessage) int {
	return emit(stdout, strings.TrimSpace(string(raw))+"\n")
}

func runStatus(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	f, code, ok := parseReadFlags("status", args, stdout, stderr)
	if !ok {
		return code
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	c := newMCPClient(f.origin)
	tty := interactive(stdin, stdout, f.asJSON)
	id := f.arg
	if id == "" {
		res, err := c.CallTool(ctx, "list_pending", map[string]string{"filter": "requested_by_me"})
		if err != nil {
			return callFailed(stderr, "status", err)
		}
		if res.IsError {
			return toolProblem(stdout, stderr, "status", f.asJSON, res.Structured)
		}
		var list lane.List
		if err := json.Unmarshal(res.Structured, &list); err != nil {
			return failure(stderr, "edict status: %v\n", err)
		}
		items, raws := statuses(stderr, "status", list.Items)
		if !tty {
			return needsChoice(stdout, "envelope_id", raws, len(raws))
		}
		if len(items) == 0 {
			return emit(stdout, "You have no changes in progress. Run edict receipt for finished ones.\n")
		}
		var choices []choice
		for _, s := range items {
			choices = append(choices, choice{label: fmt.Sprintf("%-24s %s  (%s)", lane.Mark(s.State), lane.Clean(s.Summary), lane.Short(s.EnvelopeID))})
		}
		i, err := pick(stdin, stdout, "Your changes in progress:", choices)
		if err != nil {
			return pickFailed(stdout, stderr, "status", "envelope_id", raws, len(raws), err)
		}
		if i < 0 {
			return max(emit(stdout, "Nothing chosen.\n"), lane.ExitChoose)
		}
		id = items[i].EnvelopeID
	}
	return followStatus(ctx, c, id, f, tty, stdin, stdout, stderr)
}

// followTimeout is how long status --wait waits by default.
const followTimeout = 30 * time.Minute

// pollEvery is how often a followed change is read again.
var pollEvery = 2 * time.Second

// followStatus reads a change and, in a terminal or with --wait, keeps
// reading it until it finishes, printing each new state as a line that
// stays on screen.
func followStatus(ctx context.Context, c *mcpclient.Client, id string, f readFlags, tty bool, stdin io.Reader, stdout, stderr io.Writer) int {
	if in, out, ok := fullUI(stdin, stdout); ok && tty {
		return followLive(ctx, c, id, f.origin, f.timeout, in, out, themeFor(in, out), stderr)
	}
	follow := tty || f.wait
	deadline := time.Now().Add(f.timeout)
	last := ""
	for {
		res, err := c.CallTool(ctx, "status", map[string]string{"envelope_id": id})
		if err != nil {
			if ctx.Err() != nil {
				return max(emit(stdout, "\nStopped watching. The change carries on in Edict: edict status "+lane.Clean(id)+"\n"), lane.ExitWaiting)
			}
			return callFailed(stderr, "status", err)
		}
		if res.IsError {
			return toolProblem(stdout, stderr, "status", f.asJSON, res.Structured)
		}
		var s lane.Status
		if err := json.Unmarshal(res.Structured, &s); err != nil {
			return failure(stderr, "edict status: %v\n", err)
		}
		done := lane.Terminal(s.State) || s.Pause != nil
		if !follow || done || time.Now().After(deadline) {
			if f.asJSON || !tty {
				return max(printJSONOrText(stdout, stderr, f.asJSON, f.origin, res.Structured, s), s.Exit())
			}
			code := emit(stdout, statusText(s, f.origin))
			if s.ReceiptID != "" {
				code = max(code, showReceipt(ctx, c, s.ReceiptID, f.origin, false, stdin, stdout, stderr))
			}
			return max(code, s.Exit())
		}
		if tty && s.State != last {
			if last == "" {
				_ = emit(stdout, statusText(s, f.origin))
			} else {
				_ = emit(stdout, fmt.Sprintf("  %s  %s\n", now().Format("15:04:05"), lane.Mark(s.State)))
			}
			last = s.State
		}
		select {
		case <-ctx.Done():
			return max(emit(stdout, "\nStopped watching. The change carries on in Edict: edict status "+lane.Clean(id)+"\n"), lane.ExitWaiting)
		case <-time.After(pollEvery):
		}
	}
}

// readStatus reads one change's status.
func readStatus(ctx context.Context, c *mcpclient.Client, id string) (lane.Status, *lane.Problem, error) {
	res, err := c.CallTool(ctx, "status", map[string]string{"envelope_id": id})
	if err != nil {
		return lane.Status{}, nil, err
	}
	if res.IsError {
		var p lane.Problem
		if err := json.Unmarshal(res.Structured, &p); err != nil {
			return lane.Status{}, nil, err
		}
		return lane.Status{}, &p, nil
	}
	var s lane.Status
	err = json.Unmarshal(res.Structured, &s)
	return s, nil, err
}

// followLive draws the change live in the terminal until it finishes or
// timeout passes, then prints its status and, once executed, its receipt.
// At the timeout it ends as the plain path does: the latest status and its
// exit code.
func followLive(ctx context.Context, c *mcpclient.Client, id, origin string, timeout time.Duration, in io.Reader, out io.Writer, theme tui.Theme, stderr io.Writer) int {
	s, p, err := readStatus(ctx, c, id)
	if err != nil {
		return callFailed(stderr, "status", err)
	}
	if p != nil {
		return failure(stderr, "edict status: %s\n", lane.Clean(p.Detail))
	}
	code := emit(out, statusText(s, origin))
	// The live view shows only links that pass serverLink. A link left out
	// while following is reported when the view ends.
	checked, firstNotes := checkLinks(s, origin)
	var mu sync.Mutex
	lateNotes := ""
	fetch := func(ctx context.Context) (lane.Status, error) {
		s, p, err := readStatus(ctx, c, id)
		if err == nil && p != nil {
			err = errors.New(lane.Clean(p.Detail))
		}
		s, n := checkLinks(s, origin)
		if err == nil {
			// Only notes that differ from the ones already printed are
			// still owed; a later read replaces an earlier one.
			if n == firstNotes {
				n = ""
			}
			mu.Lock()
			lateNotes = n
			mu.Unlock()
		}
		return s, err
	}
	live, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	final, stopped, err := tui.Follow(live, in, out, checked, fetch, pollEvery, theme)
	timedOut := ctx.Err() == nil && errors.Is(live.Err(), context.DeadlineExceeded)
	// Printing the final status repeats its notes; otherwise print the
	// notes from the last read here.
	if !timedOut && (stopped || err != nil || final.State == s.State) {
		mu.Lock()
		if lateNotes != "" {
			code = max(code, emit(out, lateNotes))
		}
		mu.Unlock()
	}
	switch {
	case timedOut:
		return max(code, emit(out, statusText(final, origin)), final.Exit())
	case stopped:
		return max(code, emit(out, "Stopped watching. The change carries on in Edict: edict status "+lane.Clean(id)+"\n"), lane.ExitWaiting)
	case err != nil:
		return callFailed(stderr, "status", err)
	}
	if final.State != s.State {
		code = max(code, emit(out, statusText(final, origin)))
	}
	if final.ReceiptID != "" {
		code = max(code, showReceipt(ctx, c, final.ReceiptID, origin, false, in, out, stderr))
	}
	return max(code, final.Exit())
}

func printJSONOrText(stdout, stderr io.Writer, asJSON bool, origin string, raw json.RawMessage, s lane.Status) int {
	if asJSON {
		return printServerJSON(stdout, stderr, "status", raw, origin)
	}
	return emit(stdout, statusText(s, origin))
}

func runPending(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	f, code, ok := parseReadFlags("pending", args, stdout, stderr)
	if !ok {
		return code
	}
	c := newMCPClient(f.origin)
	res, err := c.CallTool(context.Background(), "list_pending", map[string]string{"filter": "pending_for_me"})
	if err != nil {
		return callFailed(stderr, "pending", err)
	}
	if res.IsError {
		return toolProblem(stdout, stderr, "pending", f.asJSON, res.Structured)
	}
	if f.asJSON {
		return printServerJSON(stdout, stderr, "pending", res.Structured, f.origin)
	}
	var list lane.List
	if err := json.Unmarshal(res.Structured, &list); err != nil {
		return failure(stderr, "edict pending: %v\n", err)
	}
	if len(list.Items) == 0 {
		return emit(stdout, "Nothing is waiting for your approval.\n")
	}
	items, _ := statuses(stderr, "pending", list.Items)
	var b strings.Builder
	b.WriteString("Waiting for your approval (approve in the web app with your passkey):\n")
	for _, s := range items {
		fmt.Fprintf(&b, "  %s  %s\n", lane.Short(s.EnvelopeID), lane.Clean(s.Summary))
		if link, ok := serverLink(s.ApprovalURL, f.origin); ok {
			fmt.Fprintf(&b, "            %s\n", link)
		}
	}
	return emit(stdout, b.String())
}

// finished is one row of the recent-receipts list.
type finished struct {
	ReceiptID  string    `json:"receipt_id"`
	EnvelopeID string    `json:"envelope_id"`
	State      string    `json:"state"`
	Summary    string    `json:"summary"`
	CreatedAt  time.Time `json:"created_at"`
}

// recentReceipts lists the caller's finished requests that have a receipt,
// newest first.
func recentReceipts(ctx context.Context, c *mcpclient.Client, states ...string) ([]finished, error) {
	q := url.Values{"filter": {"requested_by_me"}, "limit": {strconv.Itoa(50)}}
	for _, s := range states {
		q.Add("state", s)
	}
	var page struct {
		Items []lane.EnvelopeRow `json:"items"`
	}
	if err := c.Get(ctx, "/api/v1/envelopes?"+q.Encode(), &page); err != nil {
		return nil, err
	}
	out := []finished{}
	for _, e := range page.Items {
		if e.Links.ReceiptID == "" {
			continue
		}
		r := finished{ReceiptID: e.Links.ReceiptID, EnvelopeID: e.ID, State: e.State, CreatedAt: e.CreatedAt}
		if e.Facts != nil {
			r.Summary = lane.Clean(e.Facts.Plan.Summary)
		}
		out = append(out, r)
	}
	return out, nil
}

func runReceipt(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	f, code, ok := parseReadFlags("receipt", args, stdout, stderr)
	if !ok {
		return code
	}
	ctx := context.Background()
	c := newMCPClient(f.origin)
	id := f.arg
	if id == "" {
		list, err := recentReceipts(ctx, c, "executed", "failed", "refused", "denied", "expired", "cancelled")
		if err != nil {
			return callFailed(stderr, "receipt", err)
		}
		if !interactive(stdin, stdout, f.asJSON) {
			return needsChoice(stdout, "receipt_id", list, len(list))
		}
		if len(list) == 0 {
			return emit(stdout, "You have no receipts yet.\n")
		}
		var choices []choice
		for _, r := range list {
			choices = append(choices, choice{label: fmt.Sprintf("%s  %-14s %s", r.CreatedAt.Local().Format("2006-01-02 15:04"), lane.Mark(r.State), lane.Clean(r.Summary))})
		}
		i, err := pick(stdin, stdout, "Your recent receipts:", choices)
		if err != nil {
			return pickFailed(stdout, stderr, "receipt", "receipt_id", list, len(list), err)
		}
		if i < 0 {
			return max(emit(stdout, "Nothing chosen.\n"), lane.ExitChoose)
		}
		id = list[i].ReceiptID
	}
	return showReceipt(ctx, c, id, f.origin, f.asJSON, stdin, stdout, stderr)
}

func showReceipt(ctx context.Context, c *mcpclient.Client, id, origin string, asJSON bool, stdin io.Reader, stdout, stderr io.Writer) int {
	if strings.ContainsAny(id, "/?#") {
		return usageError(stderr, fmt.Sprintf("edict receipt: %q is not a receipt id\n", id))
	}
	raw, err := c.ReadResource(ctx, "edict://receipts/"+id)
	if err != nil {
		return callFailed(stderr, "receipt", err)
	}
	if asJSON {
		return printServerJSON(stdout, stderr, "receipt", raw, origin)
	}
	var r lane.Receipt
	if err := json.Unmarshal(raw, &r); err != nil {
		return failure(stderr, "edict receipt: %v\n", err)
	}
	if in, out, ok := fullUI(stdin, stdout); ok {
		if err := tui.Print(out, tui.ReceiptCard(r, themeFor(in, out), boxStyle(stdout) == lane.ASCII)); err != nil {
			return failure(stderr, "edict receipt: could not show the receipt: %v\n", err)
		}
		return lane.ExitDone
	}
	return emit(stdout, lane.ReceiptCard(r, boxStyle(stdout)))
}

// environment is one row of list_environments.
type environment = lane.Environment

// errRefused carries a tool's problem document, so the command can print
// it as it prints any other refusal.
type errRefused struct{ problem json.RawMessage }

func (e *errRefused) Error() string { return "the Edict server refused the request" }

// maxEnvironmentPages bounds how many pages of environments are read.
const maxEnvironmentPages = 50

// environments reads every environment, a page at a time.
func environments(ctx context.Context, c *mcpclient.Client) ([]json.RawMessage, []environment, error) {
	const page = 100
	var raws []json.RawMessage
	var envs []environment
	for offset := 0; ; offset += page {
		if offset >= page*maxEnvironmentPages {
			return nil, nil, fmt.Errorf("more than %d environments; name one by id", page*maxEnvironmentPages)
		}
		res, err := c.CallTool(ctx, "list_environments", map[string]int{"limit": page, "offset": offset})
		if err != nil {
			return nil, nil, err
		}
		if res.IsError {
			return nil, nil, &errRefused{problem: res.Structured}
		}
		var out struct {
			Items []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(res.Structured, &out); err != nil {
			return nil, nil, err
		}
		for _, raw := range out.Items {
			var e environment
			if err := json.Unmarshal(raw, &e); err != nil || e.ID == "" {
				return nil, nil, errors.New("an environment Edict sent could not be read")
			}
			raws, envs = append(raws, raw), append(envs, e)
		}
		if len(out.Items) < page {
			return raws, envs, nil
		}
	}
}

// matchEnvironment returns the indexes of the environments that nameOrID
// names: an exact id, else names equal ignoring case.
func matchEnvironment(envs []environment, nameOrID string) []int {
	for i, e := range envs {
		if e.ID == nameOrID {
			return []int{i}
		}
	}
	var out []int
	for i, e := range envs {
		if strings.EqualFold(e.Name, nameOrID) {
			out = append(out, i)
		}
	}
	return out
}

// resolveEnvironment finds one environment by name or id. When none or
// several match, it asks in a terminal and otherwise prints the
// candidates; ok is false and code is the exit code then.
func resolveEnvironment(ctx context.Context, c *mcpclient.Client, cmd, nameOrID string, stdin io.Reader, stdout, stderr io.Writer, asJSON bool) (environment, json.RawMessage, int, bool) {
	raws, envs, err := environments(ctx, c)
	if err != nil {
		return environment{}, nil, listFailed(stdout, stderr, cmd, asJSON, err), false
	}
	idx := matchEnvironment(envs, nameOrID)
	if len(idx) == 1 {
		return envs[idx[0]], raws[idx[0]], 0, true
	}
	candidates := idx
	if len(idx) == 0 {
		for i := range envs {
			candidates = append(candidates, i)
		}
	}
	if !interactive(stdin, stdout, asJSON) {
		list := make([]json.RawMessage, 0, len(candidates))
		for _, i := range candidates {
			list = append(list, raws[i])
		}
		return environment{}, nil, needsChoice(stdout, "environment", list, len(list)), false
	}
	title := fmt.Sprintf("More than one environment is named %q:", nameOrID)
	if nameOrID == "" {
		title = "Which environment?"
	} else if len(idx) == 0 {
		title = fmt.Sprintf("No environment is named %q. Choose one:", nameOrID)
	}
	var choices []choice
	for _, i := range candidates {
		e := envs[i]
		choices = append(choices, choice{label: fmt.Sprintf("%-28s %-12s %-14s %s", lane.Clean(e.Name), lane.Clean(e.Status), lane.Clean(e.Region), lane.Clean(e.ID))})
	}
	n, err := pick(stdin, stdout, title, choices)
	if err != nil {
		list := make([]json.RawMessage, 0, len(candidates))
		for _, i := range candidates {
			list = append(list, raws[i])
		}
		return environment{}, nil, pickFailed(stdout, stderr, cmd, "environment", list, len(list), err), false
	}
	if n < 0 {
		return environment{}, nil, max(emit(stdout, "Nothing chosen.\n"), lane.ExitChoose), false
	}
	return envs[candidates[n]], raws[candidates[n]], 0, true
}

func runEnvironments(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	f, code, ok := parseReadFlags("environments", args, stdout, stderr)
	if !ok {
		return code
	}
	ctx := context.Background()
	c := newMCPClient(f.origin)
	if f.arg != "" {
		e, raw, code, ok := resolveEnvironment(ctx, c, "environments", f.arg, stdin, stdout, stderr, f.asJSON)
		if !ok {
			return code
		}
		if f.asJSON {
			return printJSON(stdout, raw)
		}
		return emit(stdout, environmentTable([]environment{e}))
	}
	raws, envs, err := environments(ctx, c)
	if err != nil {
		return listFailed(stdout, stderr, "environments", f.asJSON, err)
	}
	if f.asJSON {
		b, err := json.MarshalIndent(map[string]any{"items": raws}, "", "  ")
		if err != nil {
			return failure(stderr, "edict environments: %v\n", err)
		}
		return emit(stdout, string(b)+"\n")
	}
	if len(envs) == 0 {
		return emit(stdout, "You have no environments yet.\n")
	}
	return emit(stdout, environmentTable(envs))
}

func environmentTable(envs []environment) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-28s %-12s %-14s %s\n", "NAME", "STATUS", "REGION", "ID")
	for _, e := range envs {
		fmt.Fprintf(&b, "%-28s %-12s %-14s %s\n", lane.Clean(e.Name), lane.Clean(e.Status), lane.Clean(e.Region), lane.Clean(e.ID))
	}
	return b.String()
}
