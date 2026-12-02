// Package preflight implements edict preflight: a local,
// presence-only check of whether this machine holds cloud credentials a
// coding agent could use to act around Edict.
//
// It is unrelated to internal/preflight, which validates environment specs
// on the server before a provisioning workflow starts.
//
// What it may touch is fixed by the interfaces below, and a source test
// (TestSourceNeverReadsContents) keeps it that way:
//   - environment variables: whether a known name is set to a non-empty
//     value, and the list of names that are set; a value is never
//     returned, kept or printed;
//   - files: os.Stat only; a file is never opened, so its contents are
//     never read;
//   - instance metadata: whether an EC2 instance role is attached; the
//     credentials endpoint for that role is never requested;
//   - with --identity only: the developer's own aws CLI, of which only the
//     account and ARN are kept.
//
// Nothing is stored, and preflight itself sends nothing to Edict. The only
// network requests are the metadata probe and, when opted in, the aws CLI's
// own call to AWS STS. With --report, the sanitized result (report.go) goes
// into the fragment of a web page URL, and reaches Edict only when the
// developer presses Send on that page.
package preflight

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// Result is the overall verdict.
type Result string

const (
	// Keyless is the stored value for "none found": no cloud credential source
	// turned up in the places checked. It is not proof that none exist.
	Keyless Result = "keyless"
	// GovernedPath means credential sources were found: Edict is the
	// governed path, but an agent here could act around it.
	GovernedPath Result = "governed_path"
	// Incomplete means nothing was found but at least one check could not
	// run, so a clean result is not established.
	Incomplete Result = "incomplete"
)

// Source says where a finding came from.
type Source string

// Finding and check sources.
const (
	SourceEnvironment Source = "environment"
	SourceFile        Source = "file"
	SourceMetadata    Source = "metadata"
	SourceIdentity    Source = "identity"
)

// Finding is one credential source that is present. It names the source
// and says what it is; it never carries a value.
type Finding struct {
	Source Source `json:"source"`
	Name   string `json:"name"`
	Detail string `json:"detail"`
}

// Unchecked is a check that could not run, and why.
type Unchecked struct {
	Source Source `json:"source"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// Identity is the opted-in caller identity: account and ARN only. The
// aws CLI also prints a UserId; it is not kept.
type Identity struct {
	Account string `json:"account"`
	ARN     string `json:"arn"`
}

// Report is the outcome of a preflight run.
type Report struct {
	Result    Result      `json:"result"`
	Found     []Finding   `json:"found"`
	Unchecked []Unchecked `json:"unchecked"`
	// Identity is set only when --identity was given and the aws CLI
	// returned an account and ARN.
	Identity *Identity `json:"identity,omitempty"`
	// IdentityError says why an opted-in identity check failed.
	IdentityError string `json:"identity_error,omitempty"`
}

// Env answers presence questions about environment variables.
// Implementations must never return or keep a variable's value.
type Env interface {
	// IsSet reports whether name is set to a non-empty value.
	IsSet(name string) bool
	// Names lists the names of the variables that are set.
	Names() []string
}

// StatFS is the only file access preflight has: Stat, which reads a
// file's metadata and never opens it.
type StatFS interface {
	Stat(path string) (fs.FileInfo, error)
}

// Options configures a run. Nil dependencies select the real environment,
// file system, metadata service and aws CLI.
type Options struct {
	Env Env
	FS  StatFS
	// Home is the home directory the credential files are under. Empty
	// means it could not be found (HomeErr says why), and the file checks
	// are reported as unchecked.
	Home     string
	HomeErr  error
	Metadata MetadataProbe
	// SkipMetadata skips the instance metadata check.
	SkipMetadata bool
	// Identity opts in to the aws sts get-caller-identity subprocess.
	Identity bool
	Runner   Runner
	// IdentityStderr receives the aws CLI's own stderr. Nil discards it.
	IdentityStderr io.Writer
}

// envVar is one variable name preflight checks, and what its presence
// means.
type envVar struct {
	name, detail string
}

// envVars are the credential-bearing or credential-selecting variables.
// AWS names are from the AWS SDKs and Tools reference guide
// (https://docs.aws.amazon.com/sdkref/latest/guide/settings-reference.html)
// and the container credential provider
// (https://docs.aws.amazon.com/sdkref/latest/guide/feature-container-credentials.html).
var envVars = []envVar{
	{"AWS_ACCESS_KEY_ID", "AWS access key"},
	{"AWS_SECRET_ACCESS_KEY", "AWS secret key"},
	{"AWS_SESSION_TOKEN", "AWS session token"},
	{"AWS_SECURITY_TOKEN", "AWS session token (legacy name)"},
	{"AWS_BEARER_TOKEN_BEDROCK", "Amazon Bedrock API key"},
	{"AWS_PROFILE", "selects a named AWS profile"},
	{"AWS_DEFAULT_PROFILE", "selects a named AWS profile (legacy name)"},
	{"AWS_SHARED_CREDENTIALS_FILE", "points the AWS tools at a credentials file in another place"},
	{"AWS_CONFIG_FILE", "points the AWS tools at a config file in another place"},
	{"AWS_WEB_IDENTITY_TOKEN_FILE", "web identity token for assuming a role (for example EKS IRSA)"},
	{"AWS_ROLE_ARN", "role to assume with a web identity token"},
	{"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "container role credentials (ECS task role)"},
	{"AWS_CONTAINER_CREDENTIALS_FULL_URI", "container role credentials (for example EKS Pod Identity)"},
	{"AWS_CONTAINER_AUTHORIZATION_TOKEN", "authorization token for the container credentials endpoint"},
	{"AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE", "authorization token file for the container credentials endpoint"},
	// CI and pipeline tokens: each can start pipelines that hold cloud
	// credentials, or mint cloud credentials through OIDC.
	{"GITHUB_TOKEN", "GitHub token; can start pipelines that hold cloud credentials"},
	{"GH_TOKEN", "GitHub token; can start pipelines that hold cloud credentials"},
	{"ACTIONS_ID_TOKEN_REQUEST_TOKEN", "GitHub Actions OIDC token request; can mint cloud credentials"},
	{"CI_JOB_TOKEN", "GitLab CI job token"},
	{"CI_JOB_JWT", "GitLab CI job JWT; can mint cloud credentials"},
	{"CI_JOB_JWT_V2", "GitLab CI job JWT; can mint cloud credentials"},
	{"CIRCLE_OIDC_TOKEN", "CircleCI OIDC token; can mint cloud credentials"},
	{"CIRCLE_OIDC_TOKEN_V2", "CircleCI OIDC token; can mint cloud credentials"},
	{"BITBUCKET_STEP_OIDC_TOKEN", "Bitbucket Pipelines OIDC token; can mint cloud credentials"},
	{"SYSTEM_ACCESSTOKEN", "Azure Pipelines access token"},
	{"TFE_TOKEN", "HCP Terraform or Terraform Enterprise token"},
	// Other clouds and clusters the edict hook also steers.
	{"GOOGLE_APPLICATION_CREDENTIALS", "Google Cloud service account key file"},
	{"AZURE_CLIENT_SECRET", "Azure service principal secret"},
	{"ARM_CLIENT_SECRET", "Azure service principal secret (Terraform azurerm)"},
	{"KUBECONFIG", "points kubectl at a kubeconfig with cluster credentials"},
}

// envPrefixes are variable families matched by name prefix.
// TF_TOKEN_<host> is Terraform's per-host API token
// (https://developer.hashicorp.com/terraform/cli/config/config-file#environment-variable-credentials).
var envPrefixes = []envVar{
	{"TF_TOKEN_", "Terraform API token for a registry or HCP Terraform host"},
}

// credFile is one path under the home directory that preflight stats.
type credFile struct {
	rel, display, detail string
}

// credFiles are the files and directories under the home directory that
// hold or lead to credentials, at their default locations. AWS:
// https://docs.aws.amazon.com/sdkref/latest/guide/file-location.html and
// https://docs.aws.amazon.com/cli/latest/userguide/cli-configure-sso.html.
// GitHub CLI: https://cli.github.com/manual/gh_help_environment (GH_CONFIG_DIR).
// Terraform: https://developer.hashicorp.com/terraform/cli/config/config-file#credentials-1.
// kubectl: https://kubernetes.io/docs/concepts/configuration/organize-cluster-access-kubeconfig/.
// gcloud: https://cloud.google.com/sdk/docs/configurations.
// Azure CLI: https://learn.microsoft.com/en-us/cli/azure/azure-cli-configuration.
// A tool configured to keep its files elsewhere through an environment
// variable is reported by that variable's name instead, since preflight
// does not read variable values.
var credFiles = []credFile{
	{filepath.Join(".aws", "credentials"), "~/.aws/credentials", "AWS shared credentials file"},
	{filepath.Join(".aws", "config"), "~/.aws/config", "AWS shared config file; can define profiles, SSO sign-in or credential_process"},
	{filepath.Join(".aws", "sso", "cache"), "~/.aws/sso/cache", "AWS IAM Identity Center (SSO) token cache"},
	{filepath.Join(".aws", "login", "cache"), "~/.aws/login/cache", "aws login session cache"},
	{filepath.Join(".aws", "cli", "cache"), "~/.aws/cli/cache", "AWS CLI cache of assumed-role credentials"},
	{filepath.Join(".config", "gh", "hosts.yml"), "~/.config/gh/hosts.yml", "GitHub CLI hosts file; can hold a GitHub token"},
	{filepath.Join(".terraform.d", "credentials.tfrc.json"), "~/.terraform.d/credentials.tfrc.json", "Terraform API tokens"},
	{filepath.Join(".kube", "config"), "~/.kube/config", "kubeconfig; can hold cluster credentials"},
	{filepath.Join(".config", "gcloud"), "~/.config/gcloud", "Google Cloud CLI credentials and configuration"},
	{filepath.Join(".azure"), "~/.azure", "Azure CLI credentials and configuration"},
}

// imdsName names the instance metadata check in findings.
const imdsName = "EC2 instance role"

// Check runs every presence check and, when opted in, the identity check.
func Check(ctx context.Context, opts Options) Report {
	if opts.Env == nil {
		opts.Env = OSEnv{}
	}
	if opts.FS == nil {
		opts.FS = OSStat{}
	}
	r := Report{Found: []Finding{}, Unchecked: []Unchecked{}}

	for _, v := range envVars {
		if opts.Env.IsSet(v.name) {
			r.Found = append(r.Found, Finding{Source: SourceEnvironment, Name: v.name, Detail: v.detail})
		}
	}
	r.Found = append(r.Found, prefixFindings(opts.Env)...)
	checkFiles(&r, opts)
	if opts.SkipMetadata {
		r.Unchecked = append(r.Unchecked, Unchecked{Source: SourceMetadata, Name: imdsName, Reason: "skipped with --no-metadata"})
	} else {
		checkMetadata(ctx, &r, opts.Metadata)
	}

	if opts.Identity {
		runner := opts.Runner
		if runner == nil {
			runner = ExecRunner{}
		}
		stderr := opts.IdentityStderr
		if stderr == nil {
			stderr = io.Discard
		}
		id, err := CallerIdentity(ctx, runner, stderr)
		if err != nil {
			r.IdentityError = err.Error()
		} else {
			r.Identity = id
			// The aws CLI found credentials, wherever they came from, so
			// the machine is not keyless even if no check above saw them.
			r.Found = append(r.Found, Finding{Source: SourceIdentity, Name: "aws CLI",
				Detail: "aws sts get-caller-identity succeeded: the aws CLI found credentials on this machine"})
		}
	}

	switch {
	case len(r.Found) > 0:
		r.Result = GovernedPath
	case len(r.Unchecked) > 0:
		r.Result = Incomplete
	default:
		r.Result = Keyless
	}
	return r
}

// prefixFindings reports the set variables in each prefix family, sorted
// by name so output is stable.
func prefixFindings(env Env) []Finding {
	var out []Finding
	names := env.Names()
	sort.Strings(names)
	for _, p := range envPrefixes {
		for _, n := range names {
			if len(n) > len(p.name) && strings.HasPrefix(n, p.name) && env.IsSet(n) {
				out = append(out, Finding{Source: SourceEnvironment, Name: n, Detail: p.detail})
			}
		}
	}
	return out
}

// checkFiles stats each credential file. Stat never opens the file.
func checkFiles(r *Report, opts Options) {
	if opts.Home == "" {
		reason := "home directory not found"
		if opts.HomeErr != nil {
			reason += ": " + opts.HomeErr.Error()
		}
		for _, f := range credFiles {
			r.Unchecked = append(r.Unchecked, Unchecked{Source: SourceFile, Name: f.display, Reason: reason})
		}
		return
	}
	for _, f := range credFiles {
		_, err := opts.FS.Stat(filepath.Join(opts.Home, f.rel))
		switch {
		case err == nil:
			r.Found = append(r.Found, Finding{Source: SourceFile, Name: f.display, Detail: f.detail + " (exists; not opened)"})
		case absent(err):
			// Nothing to report.
		default:
			r.Unchecked = append(r.Unchecked, Unchecked{Source: SourceFile, Name: f.display, Reason: statReason(err)})
		}
	}
}

// checkMetadata asks the metadata probe whether an instance role is
// attached.
func checkMetadata(ctx context.Context, r *Report, probe MetadataProbe) {
	if probe == nil {
		probe = NewIMDSProbe()
	}
	attached, err := probe.InstanceRoleAttached(ctx)
	switch {
	case err != nil:
		r.Unchecked = append(r.Unchecked, Unchecked{Source: SourceMetadata, Name: imdsName, Reason: err.Error()})
	case attached:
		r.Found = append(r.Found, Finding{Source: SourceMetadata, Name: imdsName, Detail: "an IAM role is attached to this EC2 instance"})
	}
}

// absent treats a missing path, and a path under a regular file (ENOTDIR),
// as absent.
func absent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// statReason is the error without the path, which is already the name.
func statReason(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return "stat failed: " + pe.Err.Error()
	}
	return "stat failed: " + err.Error()
}

// OSEnv is the process environment.
type OSEnv struct{}

// IsSet reports whether name is set and non-empty. The value is compared
// with "" and dropped here; it never leaves this function.
func (OSEnv) IsSet(name string) bool {
	v, ok := os.LookupEnv(name)
	return ok && v != ""
}

// Names returns the names of the set variables. Each entry is cut at the
// first '=' and only the name is kept.
func (OSEnv) Names() []string {
	all := os.Environ()
	names := make([]string, 0, len(all))
	for _, kv := range all {
		name, _, _ := strings.Cut(kv, "=")
		if name != "" {
			names = append(names, name)
		}
	}
	return names
}

// OSStat stats paths on the real file system.
type OSStat struct{}

// Stat is os.Stat: metadata only, the file is not opened.
func (OSStat) Stat(path string) (fs.FileInfo, error) { return os.Stat(path) }
