package preflight

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Runner runs a program and returns its stdout. The program's stderr goes
// to the given writer as it is, so its messages reach the developer but
// never enter a report.
type Runner interface {
	Run(ctx context.Context, stderr io.Writer, name string, args ...string) ([]byte, error)
}

// identityTimeout bounds the aws CLI call. SSO and credential_process
// profiles can take a few seconds.
const identityTimeout = 30 * time.Second

// maxIdentityOutput bounds the aws CLI stdout preflight reads.
const maxIdentityOutput = 64 << 10

var (
	accountPattern = regexp.MustCompile(`^[0-9]{12}$`)
	// arnPattern accepts every AWS partition (aws, aws-cn, aws-us-gov, ...).
	arnPattern = regexp.MustCompile(`^arn:aws[a-z-]*:(sts|iam)::[0-9]{12}:\S+$`)
)

// ValidAccountID reports whether id has the shape of an AWS account id:
// exactly 12 ASCII digits. CallerIdentity accepts an account only if it does.
// The rule must admit exactly what the server's account check admits; a
// server-side test pins this function to it.
func ValidAccountID(id string) bool { return accountPattern.MatchString(id) }

// errAWSNotFound is returned when the aws CLI is not installed.
var errAWSNotFound = errors.New("the aws CLI was not found on PATH; install it, or run preflight without --identity")

// CallerIdentity runs the developer's own `aws sts get-caller-identity`
// and keeps only the account and ARN. The aws CLI resolves credentials
// itself; preflight never sees them. The CLI's stderr goes to stderr.
func CallerIdentity(ctx context.Context, runner Runner, stderr io.Writer) (*Identity, error) {
	ctx, cancel := context.WithTimeout(ctx, identityTimeout)
	defer cancel()
	out, err := runner.Run(ctx, stderr, "aws", "sts", "get-caller-identity", "--output", "json")
	if err != nil {
		var exitErr *exec.ExitError
		switch {
		case errors.Is(err, exec.ErrNotFound):
			return nil, errAWSNotFound
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			return nil, fmt.Errorf("aws sts get-caller-identity did not finish within %s", identityTimeout)
		case ctx.Err() != nil:
			return nil, fmt.Errorf("aws sts get-caller-identity: %w", ctx.Err())
		case errors.As(err, &exitErr):
			return nil, fmt.Errorf("aws sts get-caller-identity failed with exit status %d; its message, if any, is on stderr", exitErr.ExitCode())
		default:
			return nil, fmt.Errorf("aws sts get-caller-identity: %w", err)
		}
	}
	// Only Account and Arn are decoded; UserId and anything else the CLI
	// prints are dropped here.
	var parsed struct {
		Account string `json:"Account"`
		Arn     string `json:"Arn"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return nil, errors.New("aws sts get-caller-identity printed output that is not the expected JSON")
	}
	if !ValidAccountID(parsed.Account) || !arnPattern.MatchString(parsed.Arn) {
		return nil, errors.New("aws sts get-caller-identity did not print a valid account and ARN")
	}
	if !strings.Contains(parsed.Arn, "::"+parsed.Account+":") {
		return nil, errors.New("aws sts get-caller-identity printed an ARN from a different account")
	}
	return &Identity{Account: parsed.Account, ARN: parsed.Arn}, nil
}

// ExecRunner runs programs with os/exec, inheriting the environment, so
// the aws CLI uses the developer's own configuration.
type ExecRunner struct{}

// Run runs name with args. Stdout is captured up to maxIdentityOutput.
func (ExecRunner) Run(ctx context.Context, stderr io.Writer, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out limitedBuffer
	out.limit = maxIdentityOutput
	cmd.Stdout = &out
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	if out.overflow {
		return nil, fmt.Errorf("%s printed more than %d bytes", name, maxIdentityOutput)
	}
	return out.buf.Bytes(), nil
}

// limitedBuffer keeps the first limit bytes written to it and notes
// overflow. It accepts every write so the child never blocks on a full
// pipe.
type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	room := b.limit - b.buf.Len()
	if len(p) > room {
		b.overflow = true
		if room > 0 {
			b.buf.Write(p[:room])
		}
		return len(p), nil
	}
	b.buf.Write(p)
	return len(p), nil
}
