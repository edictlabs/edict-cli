package edictcli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/edictlabs/edict-cli/internal/edictcli/hook"
	"github.com/edictlabs/edict-cli/internal/edictcli/mcpsetup"
	"github.com/edictlabs/edict-cli/internal/edictcli/preflight"
)

const preflightUsage = `Usage:
  edict preflight [--identity] [--json] [--no-metadata] [--report [--url URL]]

Checks whether this machine holds cloud credentials a coding agent could
use to act around Edict, and says which path you are on:

  keyless        No credentials found in the places below. An agent
                 here cannot reach your cloud on its own; every change
                 goes through Edict.
  governed path  Credentials found. Edict is the governed path, where
                 rules, approvals and receipts apply, but an agent here
                 could use these credentials to act around it.
  incomplete     Nothing found, but some checks did not run (including
                 the metadata check skipped with --no-metadata).

Checks, presence only:
  - environment variables by name: AWS keys, session tokens and profile
    selectors, container and web identity credentials, CI, GitHub and
    Terraform tokens, Google Cloud, Azure and kubeconfig pointers (set
    and non-empty; the value is never kept)
  - at their default places under your home directory: ~/.aws
    credentials, config and SSO, login and CLI caches, GitHub CLI
    hosts.yml, Terraform credentials.tfrc.json, ~/.kube/config,
    ~/.config/gcloud and ~/.azure (stat only; no file is opened)
  - an EC2 instance role, through the instance metadata service (asks
    only whether a role is attached, never for its credentials)

Flags:
      --identity     Also run your own "aws sts get-caller-identity" and
                     show the account and ARN it prints. Nothing else
                     from its output is kept.
      --json         Print the result as JSON.
      --no-metadata  Skip the instance metadata check.
      --report       Also print the report Edict would store and open a
                     page in your browser where you can review it and
                     send it to Edict. The report holds the result and
                     the names of what was found or not checked, plus
                     the account and ARN only with --identity. It holds
                     no credential values or separate host-name or home-
                     directory fields; files use the fixed ~/ paths above.
                     An assumed-role ARN includes role and session names;
                     the session name may identify a person.
                     Without a browser here, the page's link is printed
                     for you to open.
      --url URL      Edict origin for --report. Default: $EDICT_URL,
                     else ` + mcpsetup.DefaultBaseURL + `
  -h, --help         Show this help

Nothing is stored, and nothing is sent to Edict unless you use --report,
and then only after you confirm in the browser. Preflight itself makes no
request to Edict: --report puts the report in the page link's fragment,
which your browser does not send to any server, and the page sends it
only when you press Send to Edict, signed in. Preflight's only network
request is the instance metadata probe (skipped with --no-metadata).
With --identity, the aws CLI reads its own configuration and calls AWS
STS, as it does whenever you run it.

Exit codes: 0 when the checks ran (whatever the result), 1 on a usage
error or when the result or the report link could not be written.
`

// preflightJSON is the --json document. It is the report plus the
// plain-words explanation of the result.
type preflightJSON struct {
	preflight.Report
	Explanation string `json:"explanation"`
}

func runPreflight(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("edict preflight", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	identity := fs.Bool("identity", false, "")
	asJSON := fs.Bool("json", false, "")
	noMetadata := fs.Bool("no-metadata", false, "")
	report := fs.Bool("report", false, "")
	base := fs.String("url", "", "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return emit(stdout, preflightUsage)
		}
		return usageError(stderr, preflightUsage)
	}
	if fs.NArg() > 0 {
		return usageError(stderr, fmt.Sprintf("edict preflight: unexpected argument %q\n", fs.Arg(0)))
	}
	urlSet := false
	fs.Visit(func(f *flag.Flag) { urlSet = urlSet || f.Name == "url" })
	if urlSet && !*report {
		return usageError(stderr, "edict preflight: --url is used only with --report\n")
	}
	if *report && *asJSON {
		return usageError(stderr, "edict preflight: --report and --json cannot be used together; --report prints the report it opens\n")
	}
	var origin string
	if *report {
		var err error
		if origin, err = reportOrigin(*base); err != nil {
			return usageError(stderr, fmt.Sprintf("edict preflight: %v\n", err))
		}
	}

	home, homeErr := os.UserHomeDir()
	result := preflight.Check(context.Background(), preflight.Options{
		Home:           home,
		HomeErr:        homeErr,
		SkipMetadata:   *noMetadata,
		Identity:       *identity,
		IdentityStderr: stderr,
	})
	if *asJSON {
		b, err := json.MarshalIndent(preflightJSON{Report: result, Explanation: preflight.Explain(result.Result)}, "", "  ")
		if err != nil {
			return max(emit(stderr, "edict preflight: "+err.Error()+"\n"), hook.ExitError)
		}
		if _, err := io.WriteString(stdout, string(b)+"\n"); err != nil {
			return max(emit(stderr, "edict preflight: could not write the result: "+err.Error()+"\n"), hook.ExitError)
		}
		return hook.ExitOK
	}
	if err := preflight.RenderText(stdout, result); err != nil {
		return max(emit(stderr, "edict preflight: could not write the result: "+err.Error()+"\n"), hook.ExitError)
	}
	if *report {
		return openReport(stdout, stderr, origin, preflight.NewPayload(result, *identity, ReleaseVersion))
	}
	return hook.ExitOK
}

// reportOrigin resolves the Edict origin for --report as edict mcp install
// does: --url, then $EDICT_URL, then Edict's production origin.
func reportOrigin(flagURL string) (string, error) {
	origin := flagURL
	if origin == "" {
		origin = os.Getenv("EDICT_URL")
	}
	if origin == "" {
		origin = mcpsetup.DefaultBaseURL
	}
	return mcpsetup.Origin(origin)
}

// openReport prints the payload the developer is about to share and the
// confirm page's link, then opens the link in the browser. It makes no
// network request: the page sends the report, with the web session, only
// when the developer presses Send to Edict there.
func openReport(stdout, stderr io.Writer, origin string, p preflight.Payload) int {
	link, err := preflight.ReportURL(origin, p)
	if err != nil {
		return failure(stderr, "edict preflight: could not build the report link: %v\n", err)
	}
	shown, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return failure(stderr, "edict preflight: could not build the report link: %v\n", err)
	}
	var b strings.Builder
	b.WriteString("\nReport for Edict. This is everything the link below carries; nothing has been sent:\n")
	b.Write(shown)
	b.WriteString("\n\nReview it on this page, signed in to Edict. Nothing is sent until you press Send to Edict there:\n")
	b.WriteString(link + "\n")
	if _, err := io.WriteString(stdout, b.String()); err != nil {
		return failure(stderr, "edict preflight: could not write the report link: %v\n", err)
	}
	var note string
	switch err := openBrowser(link); {
	case err == nil:
		note = "Opened the page in your browser.\n"
	case errors.Is(err, errNoBrowser):
		note = "No browser to open here: open the link above in a browser where you can sign in to Edict.\n"
	default:
		note = fmt.Sprintf("Could not open a browser (%v): open the link above in a browser where you can sign in to Edict.\n", err)
	}
	if _, err := io.WriteString(stdout, note); err != nil {
		return failure(stderr, "edict preflight: could not write the report link: %v\n", err)
	}
	return hook.ExitOK
}
