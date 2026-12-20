package edictcli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/edictlabs/edict-cli/internal/edictcli/auth"
	"github.com/edictlabs/edict-cli/internal/edictcli/configfile"
	"github.com/edictlabs/edict-cli/internal/edictcli/hook"
	"github.com/edictlabs/edict-cli/internal/edictcli/hooksetup"
	"github.com/edictlabs/edict-cli/internal/edictcli/mcpsetup"
	"github.com/edictlabs/edict-cli/internal/edictcli/preflight"
)

const doctorUsage = `Usage:
  edict doctor [--json] [--url URL] [--no-metadata]

doctor checks this machine's Edict setup and reports what it finds:

  - the edict version
  - the edict CLI is signed in to Edict
  - for each coding agent found: the Edict MCP server is registered with
    the right URL, and the edict hook is installed
  - edict is on this shell's PATH (agents started from a shell like this
    one run their hooks with the same PATH)
  - preflight: whether this machine holds cloud credentials

doctor only reads. For every problem it prints the command that fixes
it, for you to run; it changes nothing itself, never deletes
credentials and never signs anyone out.

Flags:
      --json         Print the checks as JSON; each problem has a "fix"
                     field with its command
      --url URL      Edict origin the MCP entries should point at.
                     Default: $EDICT_URL, else ` + mcpsetup.DefaultBaseURL + `
      --no-metadata  Skip preflight's instance metadata check. The
                     skipped check is reported as info and does not fail
                     doctor.
  -h, --help         Show this help

Exit codes: 0 when no check found a problem or could not run, 1 on a
usage error, a problem, or a check that could not run (unknown). Lines
marked info are facts, such as an agent that is not installed.
`

// Check statuses.
const (
	checkOK      = "ok"
	checkProblem = "problem"
	checkUnknown = "unknown"
	// checkInfo is a fact, not a check: nothing to find, nothing edict
	// can check from here, or a check skipped on request.
	checkInfo = "info"
)

// doctorCheck is one line of the report.
type doctorCheck struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	// Fix is the command that fixes a problem, for the person to run.
	Fix string `json:"fix,omitempty"`
}

type doctorReport struct {
	Version string        `json:"version"`
	Checks  []doctorCheck `json:"checks"`
}

// doctorEnv is what the checks read.
type doctorEnv struct {
	origin     string
	mcpURL     string
	mcpLoc     mcpsetup.Locations
	hookLoc    hooksetup.Locations
	noMetadata bool
}

func runDoctor(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("edict doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	asJSON := fs.Bool("json", false, "")
	base := fs.String("url", "", "")
	noMetadata := fs.Bool("no-metadata", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return emit(stdout, doctorUsage)
		}
		return usageError(stderr, doctorUsage)
	}
	if fs.NArg() > 0 {
		return usageError(stderr, fmt.Sprintf("edict doctor: unexpected argument %q\n", fs.Arg(0)))
	}
	origin, err := reportOrigin(*base)
	if err != nil {
		return usageError(stderr, fmt.Sprintf("edict doctor: %v\n", err))
	}
	env := doctorEnv{origin: origin, mcpURL: origin + mcpsetup.MCPPath, noMetadata: *noMetadata}
	if env.mcpLoc, err = locations(); err != nil {
		return failure(stderr, "edict doctor: %v\n", err)
	}
	if env.hookLoc, err = hookLocations(""); err != nil {
		return failure(stderr, "edict doctor: %v\n", err)
	}

	r := diagnose(env)
	if *asJSON {
		b, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return failure(stderr, "edict doctor: %v\n", err)
		}
		if _, err := io.WriteString(stdout, string(b)+"\n"); err != nil {
			return failure(stderr, "edict doctor: could not write the result: %v\n", err)
		}
	} else if _, err := io.WriteString(stdout, renderDoctor(r)); err != nil {
		return failure(stderr, "edict doctor: could not write the result: %v\n", err)
	}
	if healthy(r) {
		return hook.ExitOK
	}
	return hook.ExitError
}

// healthy reports whether no check found a problem or could not run.
func healthy(r doctorReport) bool {
	for _, c := range r.Checks {
		if c.Status == checkProblem || c.Status == checkUnknown {
			return false
		}
	}
	return true
}

// selectMCPClients finds the MCP clients that look installed; tests
// replace it.
var selectMCPClients = mcpsetup.Select

// cleanText keeps an error's text to printable characters on one line.
func cleanText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(' ')
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029':
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// withURL adds --url to a command when the origin is not the default.
func (env doctorEnv) withURL(cmd string) string {
	if env.origin == mcpsetup.DefaultBaseURL {
		return cmd
	}
	return cmd + " --url " + env.origin
}

// diagnose runs every check, agent config first, then PATH, then
// credentials.
func diagnose(env doctorEnv) doctorReport {
	r := doctorReport{Version: Version(), Checks: []doctorCheck{{ID: "version", Status: checkOK, Detail: Version()}}}

	mcpClients, err := selectMCPClients(nil, env.mcpLoc)
	switch {
	case errors.Is(err, mcpsetup.ErrNoClient):
		r.add(doctorCheck{ID: "mcp", Status: checkInfo, Detail: "no MCP client found on this machine"})
	case err != nil:
		// A failure to look is not the same as nothing found.
		r.add(doctorCheck{ID: "mcp", Status: checkUnknown, Detail: "could not look for MCP clients: " + cleanText(err.Error())})
	}
	for _, c := range mcpClients {
		r.mcpCheck(env, c)
	}

	hookClients, notes := hooksetup.Detect(env.hookLoc)
	if len(hookClients) == 0 && len(notes) == 0 {
		r.add(doctorCheck{ID: "hook", Status: checkInfo, Detail: "no coding agent with hooks found on this machine"})
	}
	for _, c := range hookClients {
		r.hookCheck(env, c)
	}
	for _, n := range notes {
		r.add(doctorCheck{ID: "hook.vscode", Status: checkInfo, Detail: n})
	}

	r.signInCheck(env)

	if len(hookClients) > 0 {
		if _, err := exec.LookPath("edict"); err != nil {
			c := doctorCheck{ID: "path", Status: checkProblem,
				Detail: "edict is not on this shell's PATH, so agents started from a shell like this one cannot run the hook"}
			if exe, err := os.Executable(); err == nil {
				c.Fix = fmt.Sprintf("export PATH=%s:\"$PATH\"", "'"+strings.ReplaceAll(filepath.Dir(exe), "'", `'\''`)+"'")
			}
			r.add(c)
		} else {
			r.add(doctorCheck{ID: "path", Status: checkOK, Detail: "edict is on PATH"})
		}
	}

	home, homeErr := os.UserHomeDir()
	pf := preflight.Check(context.Background(), preflight.Options{Home: home, HomeErr: homeErr, SkipMetadata: env.noMetadata})
	switch {
	case pf.Result == preflight.Keyless:
		r.add(doctorCheck{ID: "preflight", Status: checkOK, Detail: "no cloud credentials found"})
	case pf.Result == preflight.GovernedPath:
		var names []string
		for _, f := range pf.Found {
			names = append(names, f.Name)
		}
		r.add(doctorCheck{ID: "preflight", Status: checkProblem, Fix: "edict preflight",
			Detail: "cloud credentials found: " + strings.Join(names, ", ") + "; move them off this machine so agents use Edict (doctor never touches them)"})
	case env.noMetadata && onlyMetadataSkipped(pf):
		// Skipped on request: a fact, not a failure.
		r.add(doctorCheck{ID: "preflight", Status: checkInfo, Detail: "no cloud credentials found; the instance metadata check was skipped (--no-metadata)"})
	default:
		r.add(doctorCheck{ID: "preflight", Status: checkUnknown, Fix: "edict preflight", Detail: preflight.Explain(pf.Result)})
	}
	return r
}

// onlyMetadataSkipped reports whether the metadata check is the only one
// preflight did not run.
func onlyMetadataSkipped(pf preflight.Report) bool {
	if pf.Result != preflight.Incomplete || len(pf.Found) > 0 {
		return false
	}
	for _, u := range pf.Unchecked {
		if u.Source != preflight.SourceMetadata {
			return false
		}
	}
	return true
}

func (r *doctorReport) add(c doctorCheck) { r.Checks = append(r.Checks, c) }

func (r *doctorReport) mcpCheck(env doctorEnv, c mcpsetup.Client) {
	id := "mcp." + c.ID
	out, err := mcpsetup.Install(mcpsetup.Options{Clients: []string{c.ID}, MCPURL: env.mcpURL, DryRun: true, Loc: env.mcpLoc})
	if err == nil && len(out) != 1 {
		err = errors.New("no result")
	}
	if err != nil {
		r.add(doctorCheck{ID: id, Status: checkUnknown, Detail: fmt.Sprintf("%s: could not check: %s", c.Name, cleanText(err.Error()))})
		return
	}
	o := out[0]
	switch o.Status {
	case mcpsetup.Unchanged:
		r.add(doctorCheck{ID: id, Status: checkOK, Detail: c.Name + ": Edict MCP server registered"})
	case mcpsetup.Added:
		r.add(doctorCheck{ID: id, Status: checkProblem, Fix: env.withURL("edict connect --client " + c.ID),
			Detail: c.Name + ": Edict MCP server not registered"})
	case mcpsetup.Updated:
		// The entry points at another Edict or was changed by hand: which
		// one is right is the person's call.
		r.add(doctorCheck{ID: id, Status: checkProblem, Fix: "edict mcp install --client " + c.ID + " --url " + env.origin,
			Detail: c.Name + ": the edict entry differs from the one for " + env.mcpURL + "; check which Edict it should use before replacing it"})
	case mcpsetup.Manual:
		r.add(doctorCheck{ID: id, Status: checkInfo, Detail: c.Name + ": cannot be checked from here. " + o.Message})
	default:
		r.add(doctorCheck{ID: id, Status: checkProblem, Detail: c.Name + ": could not check: " + cleanText(o.Message)})
	}
}

func (r *doctorReport) hookCheck(env doctorEnv, c hooksetup.Client) {
	id := "hook." + c.ID
	o, err := hooksetup.Install(hooksetup.Options{Client: c.ID, DryRun: true, Loc: env.hookLoc})
	if err != nil {
		r.add(doctorCheck{ID: id, Status: checkUnknown, Detail: fmt.Sprintf("%s: could not check: %s", c.Name, cleanText(err.Error()))})
		return
	}
	switch o.Status {
	case configfile.Unchanged:
		r.add(doctorCheck{ID: id, Status: checkOK, Detail: c.Name + ": edict hook installed"})
	case configfile.Added:
		r.add(doctorCheck{ID: id, Status: checkProblem, Fix: env.withURL("edict connect --client " + c.ID),
			Detail: c.Name + ": edict hook not installed"})
	case configfile.Updated:
		// It may have been changed by hand on purpose: the person decides.
		r.add(doctorCheck{ID: id, Status: checkProblem, Fix: "edict hook install --client " + c.ID,
			Detail: c.Name + ": the edict hook differs from the standard one (it may have been changed by hand)"})
	default:
		r.add(doctorCheck{ID: id, Status: checkProblem, Detail: c.Name + ": could not check: " + cleanText(o.Message)})
	}
}

// statusWord pairs each status with a symbol, so meaning never depends on
// colour.
var statusWord = map[string]string{checkOK: "[ok]     ", checkProblem: "[problem]", checkUnknown: "[unknown]", checkInfo: "[info]   "}

func renderDoctor(r doctorReport) string {
	var b strings.Builder
	b.WriteString("edict doctor\n\n")
	problems := 0
	for _, c := range r.Checks {
		fmt.Fprintf(&b, "  %s %s\n", statusWord[c.Status], c.Detail)
		if c.Fix != "" {
			fmt.Fprintf(&b, "            fix: %s\n", c.Fix)
		}
		if c.Status == checkProblem || c.Status == checkUnknown {
			problems++
		}
	}
	if problems == 0 {
		b.WriteString("\nNothing to fix.\n")
	}
	return b.String()
}

// signInCheck reads the CLI's sign-in. It only reads: doctor never signs
// anyone in or out.
func (r *doctorReport) signInCheck(env doctorEnv) {
	rec, err := auth.Load(credentials, env.origin)
	fix := loginCommand(env.origin)
	switch {
	case errors.Is(err, auth.ErrSignedOut):
		r.add(doctorCheck{ID: "signin", Status: checkProblem, Fix: fix, Detail: "edict CLI: not signed in to " + env.origin})
	case err != nil:
		r.add(doctorCheck{ID: "signin", Status: checkUnknown, Detail: "edict CLI: could not read the sign-in: " + cleanText(err.Error())})
	case !signInUsable(rec):
		r.add(doctorCheck{ID: "signin", Status: checkProblem, Fix: fix, Detail: "edict CLI: the sign-in to " + env.origin + " has expired"})
	default:
		r.add(doctorCheck{ID: "signin", Status: checkOK, Detail: "edict CLI: signed in to " + env.origin + " as " + who(stateOf(rec))})
	}
}
