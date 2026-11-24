package preflight

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

const identityJSON = `{"UserId": "AIDA` + sentinel + `", "Account": "123456789012", "Arn": "arn:aws:iam::123456789012:user/dev"}`

type fakeRunner struct {
	out    string
	stderr string
	err    error
	gotCmd *[]string
}

func (r fakeRunner) Run(_ context.Context, stderr io.Writer, name string, args ...string) ([]byte, error) {
	if r.gotCmd != nil {
		*r.gotCmd = append([]string{name}, args...)
	}
	if r.stderr != "" {
		if _, err := io.WriteString(stderr, r.stderr); err != nil {
			return nil, err
		}
	}
	if r.err != nil {
		return nil, r.err
	}
	return []byte(r.out), nil
}

func TestCallerIdentity(t *testing.T) {
	var cmd []string
	var stderr bytes.Buffer
	id, err := CallerIdentity(context.Background(), fakeRunner{out: identityJSON, gotCmd: &cmd}, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"aws", "sts", "get-caller-identity", "--output", "json"}; !reflect.DeepEqual(cmd, want) {
		t.Errorf("command = %v, want %v", cmd, want)
	}
	if *id != (Identity{Account: "123456789012", ARN: "arn:aws:iam::123456789012:user/dev"}) {
		t.Errorf("identity = %+v", id)
	}
	if strings.Contains(fmt.Sprintf("%+v", id), sentinel) {
		t.Error("UserId was kept")
	}
	gov, err := CallerIdentity(context.Background(), fakeRunner{out: `{"Account":"123456789012","Arn":"arn:aws-us-gov:sts::123456789012:assumed-role/r/s"}`}, &stderr)
	if err != nil || gov.ARN != "arn:aws-us-gov:sts::123456789012:assumed-role/r/s" {
		t.Errorf("GovCloud ARN: %+v, %v", gov, err)
	}
}

func TestCallerIdentityErrors(t *testing.T) {
	cases := []struct {
		name string
		r    fakeRunner
		want string
	}{
		{"not installed", fakeRunner{err: &exec.Error{Name: "aws", Err: exec.ErrNotFound}}, "not found on PATH"},
		{"other run error", fakeRunner{err: errors.New("fork failed")}, "fork failed"},
		{"not json", fakeRunner{out: "Account: 1"}, "not the expected JSON"},
		{"bad account", fakeRunner{out: `{"Account":"12","Arn":"arn:aws:iam::123456789012:user/dev"}`}, "valid account and ARN"},
		{"bad arn", fakeRunner{out: `{"Account":"123456789012","Arn":"user/dev"}`}, "valid account and ARN"},
		{"mismatched account", fakeRunner{out: `{"Account":"123456789012","Arn":"arn:aws:iam::210987654321:user/dev"}`}, "different account"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := CallerIdentity(context.Background(), tc.r, io.Discard)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

// TestCallerIdentityExitStatus uses a real failing process so the error
// is a genuine *exec.ExitError. The aws CLI's stderr is passed through,
// never copied into the error.
func TestCallerIdentityExitStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	r := shRunner{script: `echo "Unable to locate credentials ` + sentinel + `" >&2; exit 253`}
	var stderr bytes.Buffer
	_, err := CallerIdentity(context.Background(), r, &stderr)
	if err == nil || !strings.Contains(err.Error(), "exit status 253") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), sentinel) {
		t.Error("the aws CLI's stderr was copied into the report")
	}
	if !strings.Contains(stderr.String(), "Unable to locate credentials") {
		t.Errorf("stderr was not passed through: %q", stderr.String())
	}
}

// shRunner runs a shell script through ExecRunner in place of the aws CLI.
type shRunner struct{ script string }

func (s shRunner) Run(ctx context.Context, stderr io.Writer, _ string, _ ...string) ([]byte, error) {
	return ExecRunner{}.Run(ctx, stderr, "sh", "-c", s.script)
}

func TestExecRunnerOutputLimit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	_, err := ExecRunner{}.Run(context.Background(), io.Discard, "sh", "-c", fmt.Sprintf("head -c %d /dev/zero", maxIdentityOutput+1))
	if err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("err = %v, want an output-limit error", err)
	}
	out, err := ExecRunner{}.Run(context.Background(), io.Discard, "sh", "-c", "printf ok")
	if err != nil || string(out) != "ok" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

// blockingRunner waits for its context, like an aws CLI stuck on an SSO
// prompt.
type blockingRunner struct{}

func (blockingRunner) Run(ctx context.Context, _ io.Writer, _ string, _ ...string) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestCallerIdentityCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := CallerIdentity(ctx, blockingRunner{}, io.Discard)
	if err == nil || !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "did not finish within") {
		t.Fatalf("err = %v, want a cancellation, not a timeout", err)
	}
}

// TestIdentitySuccessIsGovernedPath: credentials the presence checks
// missed (a credential_process, an SSO session elsewhere) still show up
// when the aws CLI resolves an identity.
func TestIdentitySuccessIsGovernedPath(t *testing.T) {
	r := Check(context.Background(), Options{
		Env: fakeEnv{}, FS: &statOnlyFS{}, Home: home, Metadata: fakeProbe{},
		Identity: true, Runner: fakeRunner{out: identityJSON},
	})
	if r.Result != GovernedPath || r.Identity == nil || len(r.Found) != 1 || r.Found[0].Source != SourceIdentity {
		t.Fatalf("report = %+v", r)
	}
	assertNoSentinel(t, r)
}

func TestIdentityFailureKeepsPresenceResult(t *testing.T) {
	r := Check(context.Background(), Options{
		Env: fakeEnv{}, FS: &statOnlyFS{}, Home: home, Metadata: fakeProbe{},
		Identity: true, Runner: fakeRunner{err: &exec.Error{Name: "aws", Err: exec.ErrNotFound}},
	})
	if r.Result != Keyless || r.Identity != nil || !strings.Contains(r.IdentityError, "not found") {
		t.Fatalf("report = %+v", r)
	}
}
