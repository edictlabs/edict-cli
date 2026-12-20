package edictcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/edictlabs/edict-cli/internal/edictcli/lane"
	"github.com/edictlabs/edict-cli/internal/edictcli/mcpclient"
	"github.com/edictlabs/edict-cli/internal/edictcli/tui"
)

const requestUsage = `Usage:
  edict request [--env NAME] [--explain TEXT] [--json] [--url URL] [DESCRIPTION...]
  edict request --file FILE [--env NAME] [--explain TEXT] [--json] [--url URL]
  edict undo [RECEIPT] [--explain TEXT] [--yes] [--json] [--url URL]
  edict open [ID] [--no-browser] [--json] [--url URL]

request asks Edict for a change, exactly as the Edict MCP tool
request_change does: the same request, checked against your org's rules
and approved by a person in the Edict web app when it needs approval. It
is sent as your agent session, never as you in the web app. edict cannot
approve anything.

  edict request --env checkout-prod "scale the api to 4 tasks"
      asks for a change to an environment in words. --env takes a name
      or an id; leave it out in a terminal to choose one.
  edict request --file change.json
      sends a full request_change request (use - for standard input).
      With --env, its spec_change.environment_id is set from the name.

In a terminal, leaving out the description asks for it. The reply shows
the plan, the approval link and what happens next.

undo asks Edict to undo an executed action from its receipt. It is a new
change request, approved like any other. Without RECEIPT it lists your
recent actions; those that cannot be undone are shown with the reason.
In a terminal it asks before sending; --yes skips that.

open opens a change's page in the web app: its approval page while it
waits for approval. It always prints the link.

When edict is not in a terminal, or with --json, it never asks: a
missing or ambiguous choice prints {"needs_choice": ..., "candidates":
[...]} and exits 3.

Exit codes: 0 done, 1 error, 3 a choice is needed, 4 waiting for
approval or running, 5 refused, denied, expired or cancelled, 6 failed or
paused, 7 not signed in.
`

type requestFlags struct {
	origin    string
	asJSON    bool
	env       string
	explain   string
	file      string
	yes       bool
	noBrowser bool
	words     []string
}

func parseRequestFlags(cmd string, args []string, stdout, stderr io.Writer) (requestFlags, int, bool) {
	fs := flag.NewFlagSet("edict "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	base := fs.String("url", "", "")
	asJSON := fs.Bool("json", false, "")
	var f requestFlags
	switch cmd {
	case "request":
		fs.StringVar(&f.env, "env", "", "")
		fs.StringVar(&f.explain, "explain", "", "")
		fs.StringVar(&f.file, "file", "", "")
	case "undo":
		fs.StringVar(&f.explain, "explain", "", "")
		fs.BoolVar(&f.yes, "yes", false, "")
	case "open":
		fs.BoolVar(&f.noBrowser, "no-browser", false, "")
	}
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return f, emit(stdout, requestUsage), false
			}
			return f, usageError(stderr, requestUsage), false
		}
		args = fs.Args()
		if len(args) > 0 {
			f.words = append(f.words, args[0])
			args = args[1:]
		}
	}
	if cmd != "request" && len(f.words) > 1 {
		return f, usageError(stderr, fmt.Sprintf("edict %s: unexpected argument %q\n", cmd, f.words[1])), false
	}
	if cmd == "request" && f.file != "" && len(f.words) > 0 {
		return f, usageError(stderr, "edict request: give a description or --file, not both\n"), false
	}
	origin, err := reportOrigin(*base)
	if err != nil {
		return f, usageError(stderr, fmt.Sprintf("edict %s: %v\n", cmd, err)), false
	}
	f.origin, f.asJSON = origin, *asJSON
	return f, 0, true
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// maxRequestFile bounds a --file request.
const maxRequestFile = 1 << 20

func runRequest(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	f, code, ok := parseRequestFlags("request", args, stdout, stderr)
	if !ok {
		return code
	}
	ctx := context.Background()
	c := newMCPClient(f.origin)
	tty := interactive(stdin, stdout, f.asJSON)

	// raw is the --file request as given. It is sent byte for byte unless
	// edict has to fill something in.
	var raw json.RawMessage
	var req map[string]any
	if f.file != "" {
		var err error
		if raw, req, err = readRequestFile(f.file, stdin); err != nil {
			return usageError(stderr, fmt.Sprintf("edict request: %v\n", err))
		}
	} else {
		desc := strings.TrimSpace(strings.Join(f.words, " "))
		if desc == "" && tty {
			var err error
			if in, out, ok := fullUI(stdin, stdout); ok {
				desc, err = tui.Ask(in, out, "Describe the change:", "scale the api to 4 tasks", promptTimeout)
			} else {
				if _, werr := io.WriteString(stdout, "Describe the change: "); werr != nil {
					return lane.ExitError
				}
				var line string
				if line, err = readLine(stdin); errors.Is(err, io.EOF) {
					err = nil
				}
				desc = strings.TrimSpace(line)
			}
			if errors.Is(err, errNoAnswer) || errors.Is(err, tui.ErrNoAnswer) {
				return max(emit(stderr, "edict request: no description given in time\n"), needsChoice(stdout, "description", []string{}, 0), lane.ExitChoose)
			}
			if err != nil {
				return failure(stderr, "edict request: %v\n", err)
			}
		}
		if desc == "" {
			return usageError(stderr, "edict request: describe the change, or pass --file\n")
		}
		req = map[string]any{"intent": map[string]any{"kind": "spec_change", "targets": []any{},
			"spec_change": map[string]any{"operation": "update", "description": desc}}}
	}
	changed := false
	if f.explain != "" {
		req["agent_explanation"] = f.explain
		changed = true
	}

	// Fill in the environment by name when the request changes one.
	if sc := specChange(req); sc != nil {
		name := f.env
		if name == "" {
			name, _ = sc["environment_id"].(string)
		}
		if name == "" || !uuidPattern.MatchString(name) {
			env, _, code, ok := resolveEnvironment(ctx, c, "request", name, stdin, stdout, stderr, f.asJSON)
			if !ok {
				return code
			}
			name = env.ID
		}
		if sc["environment_id"] != name {
			sc["environment_id"] = name
			changed = true
		}
	} else if f.env != "" {
		return usageError(stderr, "edict request: --env applies to a spec_change request only\n")
	}

	var res mcpclient.ToolResult
	var err error
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	work := func() { res, err = c.CallTool(wctx, "request_change", requestArgs(raw, req, changed)) }
	if f.asJSON {
		work()
	} else if errors.Is(withSpinner(stderr, "Planning the change and checking your org's rules", work, cancel), tui.ErrInterrupted) {
		return failure(stderr, "edict request: stopped. Edict may already have the request: check with edict status\n")
	}
	if err != nil {
		return callFailed(stderr, "request", err)
	}
	return showProposed(ctx, c, "request", f.origin, res, f.asJSON, tty, stdin, stdout, stderr)
}

// specChange returns the request's spec_change object, or nil when the
// request is another kind.
func specChange(req map[string]any) map[string]any {
	intent, _ := req["intent"].(map[string]any)
	if intent == nil || intent["kind"] != "spec_change" {
		return nil
	}
	sc, _ := intent["spec_change"].(map[string]any)
	if sc == nil {
		sc = map[string]any{}
		intent["spec_change"] = sc
	}
	return sc
}

// readRequestFile returns the request file as given and as an object to
// read. Numbers stay json.Number, so nothing loses precision if edict
// fills in a field and encodes the request again.
func readRequestFile(path string, stdin io.Reader) (json.RawMessage, map[string]any, error) {
	var r io.Reader
	if path == "-" {
		r = stdin
	} else {
		file, err := os.Open(path)
		if err != nil {
			return nil, nil, err
		}
		defer func() { _ = file.Close() }()
		r = file
	}
	b, err := io.ReadAll(io.LimitReader(r, maxRequestFile+1))
	if err != nil {
		return nil, nil, err
	}
	if len(b) > maxRequestFile {
		return nil, nil, errors.New("the request file is larger than 1 MiB")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var req map[string]any
	if err := dec.Decode(&req); err != nil || req == nil || dec.More() {
		return nil, nil, errors.New("the request file is not one JSON object")
	}
	return json.RawMessage(bytes.TrimSpace(b)), req, nil
}

// requestArgs is what request_change is sent: the file as given when
// edict changed nothing, else the request with edict's additions.
func requestArgs(raw json.RawMessage, req map[string]any, changed bool) any {
	if raw != nil && !changed {
		return raw
	}
	return req
}

// showProposed prints the reply to request_change or request_undo: the
// server's document with --json, else the plan, the status and the next
// step.
func showProposed(ctx context.Context, c *mcpclient.Client, cmd, origin string, res mcpclient.ToolResult, asJSON, tty bool, stdin io.Reader, stdout, stderr io.Writer) int {
	if res.IsError {
		return toolProblem(stdout, stderr, cmd, asJSON, res.Structured)
	}
	var s lane.Status
	if err := json.Unmarshal(res.Structured, &s); err != nil {
		return failure(stderr, "edict %s: %v\n", cmd, err)
	}
	if asJSON || !tty {
		return max(printJSONOrText(stdout, stderr, asJSON, origin, res.Structured, s), s.Exit())
	}
	var code int
	ex, err := c.CallTool(ctx, "explain", map[string]string{"envelope_id": s.EnvelopeID})
	var e lane.Envelope
	switch {
	case err != nil:
		code = emit(stderr, fmt.Sprintf("edict %s: could not read the plan: %v\n", cmd, err))
	case ex.IsError:
		code = emit(stderr, fmt.Sprintf("edict %s: could not read the plan: Edict refused to explain the change\n", cmd))
	case json.Unmarshal(ex.Structured, &e) != nil:
		code = emit(stderr, fmt.Sprintf("edict %s: could not read the plan Edict sent\n", cmd))
	default:
		if in, out, ok := fullUI(stdin, stdout); ok {
			if err := tui.Print(out, tui.PlanTree(e, themeFor(in, out), boxStyle(stdout) == lane.ASCII)); err != nil {
				code = failure(stderr, "edict %s: could not show the plan: %v\n", cmd, err)
			}
		} else {
			code = emit(stdout, lane.PlanTree(e, boxStyle(stdout) == lane.ASCII))
		}
	}
	code = max(code, emit(stdout, statusText(s, origin)))
	if !lane.Terminal(s.State) {
		code = max(code, emit(stdout, "Follow it with: edict status "+lane.Clean(s.EnvelopeID)+"\n"))
	}
	return max(code, s.Exit())
}

// withSpinner runs work with a spinner and msg on w when w is a terminal,
// and plainly everywhere else. It returns tui.ErrInterrupted after cancel
// when the person pressed Ctrl+C.
func withSpinner(w io.Writer, msg string, work, cancel func()) error {
	if f, ok := w.(*os.File); ok && !plain() && os.Getenv("NO_COLOR") == "" && isTerminal(f) {
		err := tui.Spin(f, msg, work, cancel)
		if err != nil && !errors.Is(err, tui.ErrInterrupted) {
			// The work ran; only the spinner failed. If this note cannot be
			// written either, there is nowhere left to report it, and the
			// command's own result still follows.
			_ = emit(w, fmt.Sprintf("edict: could not show progress: %v\n", err))
		}
		return err
	}
	work()
	return nil
}

// undoCandidate is one action that may be undone.
type undoCandidate struct {
	finished
	Undo *lane.Undo `json:"undo,omitempty"`
	// NoUndo is set when Edict's status for the change has no undo.
	NoUndo string `json:"no_undo,omitempty"`
	// Unreadable says why the change's status could not be read.
	Unreadable string `json:"undo_unknown,omitempty"`
}

// maxUndoCandidates bounds how many recent actions undo looks at.
const maxUndoCandidates = 20

func runUndo(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	f, code, ok := parseRequestFlags("undo", args, stdout, stderr)
	if !ok {
		return code
	}
	ctx := context.Background()
	c := newMCPClient(f.origin)
	tty := interactive(stdin, stdout, f.asJSON)
	receiptID, summary := "", ""
	if len(f.words) == 1 {
		receiptID = f.words[0]
	} else {
		list, err := recentReceipts(ctx, c, "executed")
		if err != nil {
			return callFailed(stderr, "undo", err)
		}
		if len(list) > maxUndoCandidates {
			list = list[:maxUndoCandidates]
		}
		cands := make([]undoCandidate, 0, len(list))
		for _, r := range list {
			cand := undoCandidate{finished: r}
			res, err := c.CallTool(ctx, "status", map[string]string{"envelope_id": r.EnvelopeID})
			var s lane.Status
			if err == nil && !res.IsError && json.Unmarshal(res.Structured, &s) == nil {
				cand.Undo = s.Undo
				if cand.Undo == nil {
					cand.NoUndo = "this change has no undo"
				}
			} else {
				cand.Unreadable = "could not read whether this change can be undone"
			}
			cands = append(cands, cand)
		}
		if !tty {
			return needsChoice(stdout, "receipt_id", cands, len(cands))
		}
		if len(cands) == 0 {
			return emit(stdout, "You have no executed changes to undo.\n")
		}
		var choices []choice
		for _, cand := range cands {
			ch := choice{label: cand.CreatedAt.Local().Format("2006-01-02 15:04") + "  " + lane.Clean(cand.Summary)}
			switch {
			case cand.Unreadable != "":
				ch.disabled = cand.Unreadable
			case cand.NoUndo != "":
				ch.disabled = cand.NoUndo
			case !cand.Undo.Available:
				ch.disabled = lane.Clean(cand.Undo.Reason)
				if ch.disabled == "" {
					ch.disabled = "this change cannot be undone"
				}
			}
			choices = append(choices, ch)
		}
		i, err := pick(stdin, stdout, "Your recent changes (choose one to undo):", choices)
		if err != nil {
			return pickFailed(stdout, stderr, "undo", "receipt_id", cands, len(cands), err)
		}
		if i < 0 {
			return emit(stdout, "Nothing chosen.\n")
		}
		receiptID = cands[i].ReceiptID
		if u := cands[i].Undo; u != nil {
			summary = lane.Clean(u.Summary)
		}
	}
	if strings.ContainsAny(receiptID, "/?#") {
		return usageError(stderr, fmt.Sprintf("edict undo: %q is not a receipt id\n", receiptID))
	}
	if tty && !f.yes {
		// lane.Short cleans the id before it cuts it.
		q := "Ask Edict to undo receipt " + lane.Short(receiptID)
		if summary != "" {
			q += ": " + summary
		}
		yes, err := confirm(stdin, stdout, q+"? A person approves it in the web app when it needs approval.")
		if errors.Is(err, errNoAnswer) {
			code := emit(stderr, "edict undo: no answer in time; nothing sent. Rerun with --yes to send it\n")
			return max(code, needsChoice(stdout, "confirmation", []string{"yes", "no"}, 2))
		}
		if err != nil {
			return failure(stderr, "edict undo: could not read your answer: %v\nNothing sent.\n", err)
		}
		if !yes {
			return emit(stdout, "Nothing sent.\n")
		}
	}
	req := map[string]any{"receipt_id": receiptID}
	if f.explain != "" {
		req["agent_explanation"] = f.explain
	}
	res, err := c.CallTool(ctx, "request_undo", req)
	if err != nil {
		return callFailed(stderr, "undo", err)
	}
	return showProposed(ctx, c, "undo", f.origin, res, f.asJSON, tty, stdin, stdout, stderr)
}

// serverLink returns a link Edict sent, cleaned, when it is a page on
// origin, and false otherwise. Every server link edict prints or opens goes
// through it or statusText.
func serverLink(link, origin string) (string, bool) {
	if !onOrigin(link, origin) {
		return "", false
	}
	return lane.Clean(link), true
}

// statusText is lane.StatusText with each link checked by serverLink. A
// link that is not on origin is left out and the reply says so.
func statusText(s lane.Status, origin string) string {
	s, notes := checkLinks(s, origin)
	return lane.StatusText(s) + notes
}

// checkLinks returns s with each link passed through serverLink: a link
// not on origin is removed, and notes says which were.
func checkLinks(s lane.Status, origin string) (lane.Status, string) {
	var notes []string
	if s.ApprovalURL != "" {
		link, ok := serverLink(s.ApprovalURL, origin)
		s.ApprovalURL = link
		if !ok && !lane.Terminal(s.State) {
			notes = append(notes, "  The approval link Edict sent is not on "+origin+", so it is not shown. Open the change in the web app there.\n")
		}
	}
	if s.Pause != nil && s.Pause.OperatorURL != "" {
		p := *s.Pause
		link, ok := serverLink(p.OperatorURL, origin)
		p.OperatorURL = link
		if !ok {
			notes = append(notes, "  The operator link Edict sent is not on "+origin+", so it is not shown.\n")
		}
		s.Pause = &p
	}
	return s, strings.Join(notes, "")
}

// linkKeys are the fields of Edict's documents that hold a link to a page.
var linkKeys = []string{"approval_url", "operator_url"}

// serverJSON is a document Edict sent, for --json output, with each link
// checked by serverLink: a link that is not on origin is removed, and the
// nearest object with an envelope_id (or the document itself) gets a
// link_withheld field that says so. A link that passes is already clean,
// so a document with nothing withheld is returned unchanged.
func serverJSON(raw json.RawMessage, origin string) (json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	w := linkWithholder{origin: origin}
	w.walk(v, true)
	if !w.changed {
		return raw, nil
	}
	return json.Marshal(v)
}

type linkWithholder struct {
	origin  string
	changed bool
}

// walk removes the links in v that are not on the origin and returns the
// reasons not yet recorded on an object.
func (w *linkWithholder) walk(v any, root bool) []string {
	var notes []string
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			notes = append(notes, w.walk(e, false)...)
		}
	case map[string]any:
		for _, k := range linkKeys {
			link, ok := v[k].(string)
			if !ok {
				continue
			}
			if _, ok := serverLink(link, w.origin); !ok {
				delete(v, k)
				w.changed = true
				notes = append(notes, "the "+k+" Edict sent is not on "+w.origin)
			}
		}
		for k, e := range v {
			if !slices.Contains(linkKeys, k) {
				notes = append(notes, w.walk(e, false)...)
			}
		}
		if _, ok := v["envelope_id"]; (ok || root) && len(notes) > 0 {
			slices.Sort(notes)
			v["link_withheld"] = strings.Join(notes, "; ")
			notes = nil
		}
	}
	return notes
}

// printServerJSON prints a document Edict sent, through serverJSON.
func printServerJSON(stdout, stderr io.Writer, cmd string, raw json.RawMessage, origin string) int {
	out, err := serverJSON(raw, origin)
	if err != nil {
		return failure(stderr, "edict %s: %v\n", cmd, err)
	}
	return printJSON(stdout, out)
}

// onOrigin reports whether link is a page on origin: the same scheme and
// host, and nothing but printable characters. The origin itself is https,
// or http only on a loopback host (the --url check enforces that), so a
// link here is too. edict opens no other link Edict sends.
func onOrigin(link, origin string) bool {
	if link == "" || lane.Clean(link) != link || strings.ContainsAny(link, " \\") {
		return false
	}
	u, err := url.Parse(link)
	if err != nil || u.User != nil || u.Opaque != "" {
		return false
	}
	return u.Scheme+"://"+u.Host == origin && (u.Scheme == "https" || u.Scheme == "http" && strings.HasPrefix(origin, "http://"))
}

// confirm asks a yes or no question; only y or yes is yes.
func confirm(stdin io.Reader, stdout io.Writer, question string) (bool, error) {
	if _, err := io.WriteString(stdout, question+" [y/N]: "); err != nil {
		return false, err
	}
	line, err := readLine(stdin)
	if err != nil {
		return false, err
	}
	a := strings.ToLower(strings.TrimSpace(line))
	return a == "y" || a == "yes", nil
}

func runOpen(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	f, code, ok := parseRequestFlags("open", args, stdout, stderr)
	if !ok {
		return code
	}
	ctx := context.Background()
	c := newMCPClient(f.origin)
	id := ""
	if len(f.words) == 1 {
		id = f.words[0]
	} else {
		res, err := c.CallTool(ctx, "list_pending", map[string]string{"filter": "requested_by_me"})
		if err != nil {
			return callFailed(stderr, "open", err)
		}
		if res.IsError {
			return toolProblem(stdout, stderr, "open", f.asJSON, res.Structured)
		}
		var list lane.List
		if err := json.Unmarshal(res.Structured, &list); err != nil {
			return failure(stderr, "edict open: %v\n", err)
		}
		items, raws := statuses(stderr, "open", list.Items)
		if !interactive(stdin, stdout, f.asJSON) {
			return needsChoice(stdout, "envelope_id", raws, len(raws))
		}
		var choices []choice
		for _, s := range items {
			choices = append(choices, choice{label: fmt.Sprintf("%-24s %s", lane.Mark(s.State), lane.Clean(s.Summary))})
		}
		if len(choices) == 0 {
			return emit(stdout, "You have no changes in progress.\n")
		}
		i, err := pick(stdin, stdout, "Open which change?", choices)
		if err != nil {
			return pickFailed(stdout, stderr, "open", "envelope_id", raws, len(raws), err)
		}
		if i < 0 {
			return emit(stdout, "Nothing chosen.\n")
		}
		id = items[i].EnvelopeID
	}
	if !uuidPattern.MatchString(id) {
		return usageError(stderr, fmt.Sprintf("edict open: %q is not a change id\n", id))
	}
	res, err := c.CallTool(ctx, "status", map[string]string{"envelope_id": id})
	if err != nil {
		return callFailed(stderr, "open", err)
	}
	if res.IsError {
		return toolProblem(stdout, stderr, "open", f.asJSON, res.Structured)
	}
	var s lane.Status
	if err := json.Unmarshal(res.Structured, &s); err != nil {
		return failure(stderr, "edict open: %v\n", err)
	}
	link := f.origin + "/envelopes/" + id
	withheld := ""
	switch {
	case s.Pause != nil && onOrigin(s.Pause.OperatorURL, f.origin):
		link, _ = serverLink(s.Pause.OperatorURL, f.origin)
	case s.State == "awaiting_approval" && onOrigin(s.ApprovalURL, f.origin):
		link, _ = serverLink(s.ApprovalURL, f.origin)
	case s.Pause != nil && s.Pause.OperatorURL != "":
		withheld = "the operator_url Edict sent is not on " + f.origin
	case s.State == "awaiting_approval" && s.ApprovalURL != "":
		withheld = "the approval_url Edict sent is not on " + f.origin
	}
	if f.asJSON {
		doc := map[string]string{"url": link}
		if withheld != "" {
			doc["link_withheld"] = withheld
		}
		b, err := json.Marshal(doc)
		if err != nil {
			return failure(stderr, "edict open: %v\n", err)
		}
		return emit(stdout, string(b)+"\n")
	}
	code = emit(stdout, link+"\n")
	// Only a person at a terminal gets a browser; an agent gets the link.
	if !f.noBrowser && interactive(stdin, stdout, false) {
		if err := openBrowser(link); err != nil {
			code = max(code, emit(stderr, "Could not open a browser here; open the link above.\n"))
		}
	}
	return code
}
